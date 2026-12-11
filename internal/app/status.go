package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/config"
	"github.com/virtpriv/node/internal/monero"
	"github.com/virtpriv/node/internal/servicecontrol"
	"github.com/virtpriv/node/internal/system"
)

// Observation retains the last successful value and the latest read error.
// A zero observation is unavailable, not a successful zero or empty result.
type Observation[T any] struct {
	Value      T
	ObservedAt time.Time
	Err        error
}

func (o Observation[T]) Known() bool { return !o.ObservedAt.IsZero() }
func (o Observation[T]) Fresh() bool { return o.Known() && o.Err == nil }

func observe[T any](value T, err error) Observation[T] {
	o := Observation[T]{Err: err}
	if err == nil {
		o.Value, o.ObservedAt = value, time.Now()
	}
	return o
}

func retain[T any](next, previous Observation[T]) Observation[T] {
	if !next.Known() && next.Err != nil {
		next.Value, next.ObservedAt = previous.Value, previous.ObservedAt
	}
	return next
}

type StatusSnapshot struct {
	Services      map[string]Observation[bool]
	Disk          Observation[system.DiskInfo]
	Memory        Observation[system.MemInfo]
	MoneroEnabled bool
	Monero        Observation[monero.Info]
	// Reboot is the restart flag, which every account can read. It shows
	// the Reboot button and the waiting restart at once, also while vpnd
	// gives no answer. Whether a restart is late is vpnd's to judge.
	Reboot Observation[system.RebootFlag]
	// Promises is vpnd's last answer on the facts behind vpn's promises. It
	// is read apart from the rest, at its own pace, since it takes far
	// longer.
	Promises Observation[api.PromiseFacts]
}

// Retain combines failures with the last good values of the previous snapshot.
func (s StatusSnapshot) Retain(previous StatusSnapshot) StatusSnapshot {
	for name, value := range s.Services {
		s.Services[name] = retain(value, previous.Services[name])
	}
	s.Disk = retain(s.Disk, previous.Disk)
	s.Memory = retain(s.Memory, previous.Memory)
	if s.MoneroEnabled {
		s.Monero = retain(s.Monero, previous.Monero)
	}
	s.Reboot = retain(s.Reboot, previous.Reboot)
	// Collect does not ask the promise facts, so the answer in hand stays.
	s.Promises = previous.Promises
	return s
}

// WithPromises is the snapshot with a new read of the promise facts. A
// failed read keeps the last answer with its time.
func (s StatusSnapshot) WithPromises(next Observation[api.PromiseFacts]) StatusSnapshot {
	s.Promises = retain(next, s.Promises)
	return s
}

type statusSources struct {
	service       func(context.Context, string) (bool, error)
	disk          func(context.Context, string) (system.DiskInfo, error)
	memory        func() (system.MemInfo, error)
	reboot        func() (system.RebootFlag, error)
	moneroEnabled func() bool
	moneroInfo    func(context.Context) (monero.Info, error)
	// promises asks vpnd, which reads the machine as root.
	promises func(context.Context) (api.PromiseFacts, error)
}

// StatusCollector owns observation I/O for one terminal session. Scheduling
// and publication stay with the caller. The reads share a deadline and are
// not an atomic snapshot.
type StatusCollector struct {
	sources statusSources
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	closed  bool
	calls   sync.WaitGroup
}

func readNodeService(ctx context.Context, name string) (bool, error) {
	unit := servicecontrol.Unit(name)
	if unit == "" {
		return false, errors.New("unknown node service")
	}
	return system.ReadServiceActive(ctx, unit)
}

func readMoneroEnabled() bool {
	cfg, err := config.Load()
	return err == nil && cfg.MoneroEnabled
}

func NewStatusCollector() *StatusCollector {
	ctx, cancel := context.WithCancel(context.Background())
	return &StatusCollector{ctx: ctx, cancel: cancel, sources: statusSources{
		service:       readNodeService,
		disk:          system.ReadDisk,
		memory:        system.ReadMemory,
		reboot:        system.ReadRebootFlag,
		moneroEnabled: readMoneroEnabled,
		moneroInfo:    monero.GetInfo,
		promises: func(ctx context.Context) (api.PromiseFacts, error) {
			var result api.PromiseFacts
			err := api.Call(ctx, api.VerbReadPromiseFacts, nil, &result)
			return result, err
		},
	}}
}

// Close cancels and joins local readers.
func (c *StatusCollector) Close() {
	c.mu.Lock()
	c.closed = true
	c.cancel()
	c.mu.Unlock()
	c.calls.Wait()
}

// StatusServices are the services System lists.
func StatusServices(moneroEnabled bool) []string {
	if moneroEnabled {
		return []string{"tor", "monerod"}
	}
	return []string{"tor"}
}

func (c *StatusCollector) Collect() StatusSnapshot {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return StatusSnapshot{}
	}
	c.calls.Add(1)
	c.mu.Unlock()
	defer c.calls.Done()
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()
	moneroOn := c.sources.moneroEnabled != nil && c.sources.moneroEnabled()
	s := StatusSnapshot{
		Services:      make(map[string]Observation[bool]),
		MoneroEnabled: moneroOn,
	}
	var wg sync.WaitGroup
	var servicesMu sync.Mutex
	for _, name := range StatusServices(moneroOn) {
		wg.Go(func() {
			value := observe(c.sources.service(ctx, name))
			servicesMu.Lock()
			s.Services[name] = value
			servicesMu.Unlock()
		})
	}
	wg.Go(func() { s.Disk = observe(c.sources.disk(ctx, "/")) })
	wg.Go(func() { s.Memory = observe(c.sources.memory()) })
	wg.Go(func() { s.Reboot = observe(c.sources.reboot()) })
	if moneroOn && c.sources.moneroInfo != nil {
		wg.Go(func() { s.Monero = observe(c.sources.moneroInfo(ctx)) })
	}
	wg.Wait()
	return s
}

// promiseFactsTimeout is above the 90 seconds vpnd gives the read.
const promiseFactsTimeout = 100 * time.Second

// Promises asks vpnd for every fact behind vpn's promises. An older vpnd
// refuses the request, and one that does not answer fails it. Either way
// the result is a failed read, which shows nothing it did not show before.
func (c *StatusCollector) Promises() Observation[api.PromiseFacts] {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return Observation[api.PromiseFacts]{}
	}
	c.calls.Add(1)
	c.mu.Unlock()
	defer c.calls.Done()
	ctx, cancel := context.WithTimeout(c.ctx, promiseFactsTimeout)
	defer cancel()
	return observe(c.sources.promises(ctx))
}

// SystemWarning reports whether the owner should look at System. That is
// when a service stopped, or a fact behind a promise does not hold or cannot
// be told. Each
// reading counts by its last known value, so a failed read keeps a warning
// it showed, and one never read sets none.
func (s StatusSnapshot) SystemWarning() bool {
	for _, o := range s.Services {
		if o.Known() && !o.Value {
			return true
		}
	}
	return len(PromiseWarnings(s.Promises.Value)) > 0
}

// PutBackSteps is what Put back would do for the warnings, each step once,
// in the answer's order.
func PutBackSteps(p api.PromiseFacts) []api.PutBackStep {
	var steps []api.PutBackStep
	for _, f := range PromiseWarnings(p) {
		for _, step := range f.PutBack {
			if !slices.ContainsFunc(steps, func(s api.PutBackStep) bool { return s.ID == step.ID }) {
				steps = append(steps, step)
			}
		}
	}
	return steps
}

// PromiseWarnings are the facts that do not hold or cannot be told, in the
// answer's order.
func PromiseWarnings(p api.PromiseFacts) []api.PromiseFact {
	var warnings []api.PromiseFact
	for _, f := range p.Facts {
		if f.Answer != api.FactHolds {
			warnings = append(warnings, f)
		}
	}
	return warnings
}
