package core

import (
	"reflect"
	"testing"
)

func TestRing(t *testing.T) {
	r := NewRing[int](3)
	if r.Len() != 0 || len(r.Last(0)) != 0 {
		t.Fatal("new ring not empty")
	}
	r.Push(1)
	r.Push(2)
	if !reflect.DeepEqual(r.Last(0), []int{1, 2}) {
		t.Errorf("got %v", r.Last(0))
	}
	r.Push(3)
	r.Push(4)
	r.Push(5)
	if r.Len() != 3 || r.Cap() != 3 {
		t.Errorf("len=%d cap=%d", r.Len(), r.Cap())
	}
	if !reflect.DeepEqual(r.Last(0), []int{3, 4, 5}) {
		t.Errorf("got %v", r.Last(0))
	}
	if !reflect.DeepEqual(r.Last(2), []int{4, 5}) {
		t.Errorf("got %v", r.Last(2))
	}
	if !reflect.DeepEqual(r.Last(99), []int{3, 4, 5}) {
		t.Errorf("got %v", r.Last(99))
	}
	r.Reset()
	if r.Len() != 0 {
		t.Error("reset")
	}
	if NewRing[int](0).Cap() != 1 {
		t.Error("min capacity")
	}
}
