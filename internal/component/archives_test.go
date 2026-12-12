package component

import "testing"

func TestValidVersion(t *testing.T) {
	for _, v := range []string{"0.18.5.5", "0.18.10.0", "1.0.0.0"} {
		if !ValidVersion(Monero, v) {
			t.Errorf("ValidVersion(Monero, %q) = false, want true", v)
		}
	}
	for _, v := range []string{"", "0.18.5", "0.18.05.5", "v0.18.5.5", "0.18.5.5-rc1", "../0.18.5.5"} {
		if ValidVersion(Monero, v) {
			t.Errorf("ValidVersion(Monero, %q) = true, want false", v)
		}
	}
}

func TestUsedArchive(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"monero-linux-x64-v0.18.5.4.tar.bz2", true},
		{"monero-linux-x64-v" + MoneroVersion + ".tar.bz2", true},
		{"monero-linux-x64-v0.18.5.6.tar.bz2", false},
		{"monero-linux-x64-v0.18.10.0.tar.bz2", false},
		{"monero-linux-x64-v1.0.0.0.tar.bz2", false},
		{"monero-linux-x64-v0.18.5.5.tar.gz", false},
		{"unrelated.tar.bz2", false},
	}
	for _, tc := range cases {
		c, used := UsedArchive(tc.name)
		if used != tc.want {
			t.Errorf("UsedArchive(%q) = (%q, %v), want used=%v", tc.name, c, used, tc.want)
		}
		if used && c != Monero {
			t.Errorf("UsedArchive(%q) component = %q, want %q", tc.name, c, Monero)
		}
	}
}

func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"0.18.5.4", "0.18.5.5", -1},
		{"0.18.5.5", "0.18.5.5", 0},
		{"0.18.5.6", "0.18.5.5", 1},
		{"0.18.10.0", "0.18.5.5", 1},
		{"1.0.0.0", "0.18.5.5", 1},
	} {
		if got := Compare(tc.a, tc.b); got != tc.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
