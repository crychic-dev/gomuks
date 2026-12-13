package slidingsync

// Window grows a list range in batches until it covers every room, so the
// first rooms arrive quickly and the rest load in the background.
type Window struct {
	First int
	Batch int

	upper   int
	full    bool
	covered int
	count   int
}

// Range returns the range for the next request, or nil once it covers every room.
func (w *Window) Range() *[2]int {
	if w.full {
		return nil
	}
	if w.upper == 0 {
		w.upper = w.First - 1
	}
	return &[2]int{0, w.upper}
}

// Growing reports whether more batches are needed. Growing requests should not
// long-poll, so each batch returns as soon as it is ready.
func (w *Window) Growing() bool {
	return !w.full
}

// Update applies the list count from a response to the request built by Range.
func (w *Window) Update(count int) {
	w.count = count
	if w.full {
		w.covered = count
		return
	}
	w.covered = min(w.upper+1, count)
	if w.upper+1 >= count {
		w.full = true
	} else {
		w.upper += w.Batch
	}
}

// Progress returns how many rooms the responses so far covered out of the
// list count; both are zero before the first response.
func (w *Window) Progress() (covered, count int) {
	return w.covered, w.count
}

// Reset starts over from the first batch.
func (w *Window) Reset() {
	w.upper, w.full, w.covered, w.count = 0, false, 0, 0
}
