package vpnd

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/host"
	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/update/files"
)

// ── The promise facts ────────────────────────────────────
//
// One read asks every fact behind vpn's promises to owners, side by side,
// for System. It changes nothing on the machine. The read waits 80 seconds,
// after which a question still open answers "cannot tell" and runs on to its
// programs' own limits. Then it waits up to 8 more for what Put back would
// do under the answers that do not hold. The connection has 90.
//
// A read starts some forty programs as root, so one runs at a time. A
// caller that arrives during a read waits for it and then asks again, since
// that read began before the caller's own change of the machine may have
// ended. Callers that waited together share the next read.

const (
	watchLimit    = 80 * time.Second
	watchDeadline = 90 * time.Second
	// An answer is one line of at most a megabyte for the client. A fact's
	// findings are cut to maxDetails paragraphs of maxDetailBytes each, and
	// an answer still over maxAnswerBytes goes without its details. vpn.log
	// holds every finding whole.
	maxDetails     = 20
	maxDetailBytes = 2000
	maxAnswerBytes = 512 << 10
)

var (
	watchFacts = host.WatchFacts
	seenFile   = paths.PromiseFactsSeen
	// watchMu admits one read at a time. last is the newest finished read
	// and when it began.
	watchMu sync.Mutex
	last    struct {
		began  time.Time
		answer api.PromiseFacts
	}
)

func readPromiseFacts(_ *call, params json.RawMessage) (any, error) {
	if err := noParams(params); err != nil {
		return nil, err
	}
	arrived := time.Now()
	watchMu.Lock()
	defer watchMu.Unlock()
	if last.began.After(arrived) {
		return last.answer, nil
	}
	began := time.Now()
	w := watchFacts(watchLimit)
	logChanges(w.Facts)
	last.began, last.answer = began, promiseFacts(w)
	return last.answer, nil
}

// moreInLog stands in an answer for the findings left out of it.
var moreInLog = "More is in " + paths.LogFile + "."

// promiseFacts is a read as the API answers it, within the client's line.
func promiseFacts(w host.Watch) api.PromiseFacts {
	result := api.PromiseFacts{Facts: make([]api.PromiseFact, len(w.Facts)), Restart: api.Restart{
		Late: w.Restart.Late, Automatic: w.Restart.Automatic,
	}}
	for i, f := range w.Facts {
		var details []string
		for _, d := range f.Details {
			if len(details) == maxDetails {
				details = append(details, moreInLog)
				break
			}
			if len(d) > maxDetailBytes {
				cut := maxDetailBytes
				for cut > 0 && !utf8.RuneStart(d[cut]) {
					cut--
				}
				d = d[:cut] + " … " + moreInLog
			}
			details = append(details, d)
		}
		result.Facts[i] = api.PromiseFact{ID: f.ID, Promise: string(f.Promise),
			Answer: string(f.Answer), Line: f.Line, Details: details, Stands: f.Stands}
		for _, p := range f.PutBack {
			result.Facts[i].PutBack = append(result.Facts[i].PutBack, api.PutBackStep{ID: p.ID, What: p.What})
		}
	}
	if raw, err := json.Marshal(result); err != nil || len(raw) > maxAnswerBytes {
		for i := range result.Facts {
			if len(result.Facts[i].Details) > 0 {
				result.Facts[i].Details = []string{moreInLog}
			}
		}
	}
	return result
}

// logChanges writes a line to vpn.log for each fact whose answer or finding
// is not the one of the read before, so the log shows when a promise stopped
// holding and when it held again. The answers of the read before are kept
// until the machine restarts. A fact first seen holding gets no line.
func logChanges(answers []host.FactAnswer) {
	seen := map[string]string{}
	if data, err := os.ReadFile(seenFile); err == nil {
		_ = json.Unmarshal(data, &seen)
	}
	now := map[string]string{}
	for _, f := range answers {
		if f.Answer == host.Holds {
			if seen[f.ID] != "" {
				logger.System("Promise check, holds again: %s", f.Name)
			}
			continue
		}
		now[f.ID] = fmt.Sprintf("%s: %v", f.Answer, f.Err)
		if now[f.ID] == seen[f.ID] {
			continue
		}
		words := "does not hold"
		if f.Answer == host.CannotTell {
			words = "cannot tell"
		}
		logger.System("Promise check, %s: %s: %v", words, f.Name, f.Err)
	}
	if maps.Equal(now, seen) {
		return
	}
	data, err := json.Marshal(now)
	if err == nil {
		if err = files.Directory(filepath.Dir(seenFile), 0o700); err == nil {
			err = files.Write(seenFile, data, 0o600)
		}
	}
	if err != nil {
		logger.System("Promise check: cannot keep the answers of this read, so the next read logs them again: %v", err)
	}
}
