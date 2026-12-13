package slidingsync

import "testing"

func TestWindow(t *testing.T) {
	w := Window{First: 20, Batch: 100}
	for _, step := range []struct {
		want  *[2]int
		count int
	}{
		{&[2]int{0, 19}, 250},
		{&[2]int{0, 119}, 250},
		{&[2]int{0, 219}, 250},
		{&[2]int{0, 319}, 250},
		{nil, 251},
	} {
		got := w.Range()
		if (got == nil) != (step.want == nil) || (got != nil && *got != *step.want) {
			t.Fatalf("range = %v, want %v", got, step.want)
		}
		w.Update(step.count)
	}
	if w.Growing() {
		t.Error("still growing after covering every room")
	}
	if covered, count := w.Progress(); covered != 251 || count != 251 {
		t.Errorf("progress = %d/%d", covered, count)
	}
	w.Reset()
	if r := w.Range(); r == nil || *r != [2]int{0, 19} {
		t.Errorf("after reset range = %v", r)
	}
}
