package db

import "testing"

func TestFold(t *testing.T) {
	for in, want := range map[string]string{"Über": "uber", "ÉCOLE Ç": "ecole c", "Straße": "straße", "abc": "abc"} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}
