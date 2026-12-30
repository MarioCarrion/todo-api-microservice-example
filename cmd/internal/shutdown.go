package internal

import "time"

// WaitTimeout calls fn and waits at most timeout for it to return, it reports whether it did. fn keeps running in
// the background when it doesn't.
func WaitTimeout(fn func(), timeout time.Duration) bool {
	doneC := make(chan struct{})

	go func() {
		fn()
		close(doneC)
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-doneC:
		return true
	case <-timer.C:
		return false
	}
}
