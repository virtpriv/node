package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/logger"
)

type statusReader interface {
	Collect() app.StatusSnapshot
	Promises() app.Observation[api.PromiseFacts]
	Close()
}

type statusRequest struct {
	revision uint64
}

type statusResultMsg struct {
	request  *statusRequest
	snapshot app.StatusSnapshot
}

type promisesResultMsg struct {
	request     *statusRequest
	observation app.Observation[api.PromiseFacts]
}

// readGate admits one read at a time for one reader. An ask during a read
// becomes one read after it, never a second reader or a queue. A read that
// began before the last change of the machine is not shown and is asked
// again.
type readGate struct {
	active   *statusRequest
	pending  bool
	revision uint64
}

func (g *readGate) admit() *statusRequest {
	if g.active != nil {
		g.pending = true
		return nil
	}
	g.active = &statusRequest{revision: g.revision}
	return g.active
}

// complete ends the read of request. ok is false for a result that is not
// the running read's. show says whether its result may be shown, again
// whether another read is due.
func (g *readGate) complete(request *statusRequest) (show, again, ok bool) {
	if request == nil || request != g.active {
		return false, false, false
	}
	g.active = nil
	show = request.revision == g.revision
	again = g.pending || !show
	g.pending = false
	return show, again, true
}

func requestStatusCmd() tea.Msg { return refreshStatusMsg{} }

func requestPromisesCmd() tea.Msg { return refreshPromisesMsg{} }

// Every trigger reaches this gate on the event loop.
func (m *Model) admitStatus() tea.Cmd {
	request := m.status.admit()
	if request == nil {
		return nil
	}
	collector := m.statusCollector
	return func() tea.Msg {
		return statusResultMsg{request: request, snapshot: collector.Collect()}
	}
}

func (m *Model) completeStatus(msg statusResultMsg) tea.Cmd {
	show, again, ok := m.status.complete(msg.request)
	if !ok {
		return nil
	}
	if show {
		if m.screenCtx.Status != nil {
			msg.snapshot = msg.snapshot.Retain(*m.screenCtx.Status)
		}
		m.screenCtx.Status = &msg.snapshot
		if msg.snapshot.MoneroEnabled && m.screenCtx.Cfg != nil {
			m.screenCtx.Cfg.MoneroEnabled = true
		}
	}
	if again {
		return m.admitStatus()
	}
	return nil
}

// admitPromises starts a read of the promise facts, which vpnd answers in
// well under two minutes.
func (m *Model) admitPromises() tea.Cmd {
	request := m.promises.admit()
	if request == nil {
		return nil
	}
	m.screenCtx.PromisesAsking = true
	collector := m.statusCollector
	return func() tea.Msg {
		return promisesResultMsg{request: request, observation: collector.Promises()}
	}
}

func (m *Model) completePromises(msg promisesResultMsg) tea.Cmd {
	show, again, ok := m.promises.complete(msg.request)
	if !ok {
		return nil
	}
	m.screenCtx.PromisesAsking = false
	if show {
		if err := msg.observation.Err; err != nil {
			logger.TUI("read the promise facts: %v", err)
		}
		var status app.StatusSnapshot
		if m.screenCtx.Status != nil {
			status = *m.screenCtx.Status
		}
		status = status.WithPromises(msg.observation)
		m.screenCtx.Status = &status
	}
	if again {
		return m.admitPromises()
	}
	return nil
}

// refreshAfterChange reads everything again once a change of the machine
// ended.
func (m *Model) refreshAfterChange() tea.Cmd {
	return tea.Batch(m.admitStatus(), m.admitPromises())
}

// invalidatePromises marks the promise facts in hand as older than a change
// of the machine and drops a read that runs now.
func (m *Model) invalidatePromises(err error) {
	m.promises.revision++
	if status := m.screenCtx.Status; status != nil {
		status.Promises.Err = err
	}
}

func (m *Model) invalidateHostStatus(err error) {
	m.status.revision++
	m.invalidatePromises(err)
	if status := m.screenCtx.Status; status != nil {
		// Keep the last good values while new reads recover.
		for name, observation := range status.Services {
			observation.Err = err
			status.Services[name] = observation
		}
		status.Reboot.Err, status.Disk.Err, status.Memory.Err = err, err, err
	}
}
