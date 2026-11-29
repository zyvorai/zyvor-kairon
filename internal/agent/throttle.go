// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import "time"

// rewriteInterval is how long an unchanged document is trusted before it is
// written to FluxVM again, which repairs a lost dataplane attachment and
// resolves FQDN rules again. Rewriting on every resync can drop packets.
const rewriteInterval = 5 * time.Minute

// writeRecord is what was last written to FluxVM under one key, what it read
// back as (network policies only), and when.
type writeRecord struct {
	value, readBack string
	at              time.Time
}

// recentWrite returns the record for key if value was written to it less than
// rewriteInterval ago. Reconcile goroutine only, like the calls below.
func (a *Agent) recentWrite(key, value string) (writeRecord, bool) {
	rec, ok := a.written[key]
	if !ok || rec.value != value || time.Since(rec.at) >= rewriteInterval {
		return writeRecord{}, false
	}
	return rec, true
}

func (a *Agent) rememberWrite(key, value, readBack string) {
	if a.written == nil {
		a.written = map[string]writeRecord{}
	}
	a.written[key] = writeRecord{value: value, readBack: readBack, at: time.Now()}
}

func (a *Agent) forgetWrite(key string) { delete(a.written, key) }

// pruneWrites drops expired records, such as those of deleted runtimes.
func (a *Agent) pruneWrites() {
	for key, rec := range a.written {
		if time.Since(rec.at) >= rewriteInterval {
			delete(a.written, key)
		}
	}
}

// failedAttempt is the last failure of an expensive operation.
type failedAttempt struct {
	err error
	at  time.Time
}

// recentFailure returns the error of the last attempt at key while a retry is
// not yet due. The caller reports it again instead of starting over: every
// resync would otherwise repeat the work.
func (a *Agent) recentFailure(key string, delay time.Duration) error {
	v, ok := a.failures.Load(key)
	if !ok {
		return nil
	}
	f := v.(failedAttempt)
	if time.Since(f.at) >= delay {
		a.failures.Delete(key)
		return nil
	}
	return f.err
}

func (a *Agent) rememberFailure(key string, err error) {
	a.failures.Store(key, failedAttempt{err: err, at: time.Now()})
}
