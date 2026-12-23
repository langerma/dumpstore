package main

import (
	"flag"
	"io"
	"slices"
	"testing"
)

// TestRemovedTLSFlags: the flags of the removed built-in TLS (#190) still
// parse, so an old unit file starts, and are reported for the warning.
func TestRemovedTLSFlags(t *testing.T) {
	newFS := func() *flag.FlagSet {
		fs := flag.NewFlagSet("dumpstore", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.String("addr", ":8080", "")
		fs.Bool("tls", false, "")
		fs.String("tls-port", "", "")
		fs.String("http-port", "", "")
		return fs
	}
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"-addr", ":9090"}, nil},
		{[]string{"--tls"}, []string{"--tls"}},
		{[]string{"--tls", "--tls-port", "8443", "--http-port", "8080"}, []string{"--http-port", "--tls", "--tls-port"}},
	} {
		fs := newFS()
		if err := fs.Parse(tc.args); err != nil {
			t.Fatalf("%v: old flags must still parse: %v", tc.args, err)
		}
		if got := removedTLSFlags(fs); !slices.Equal(got, tc.want) {
			t.Errorf("%v: removedTLSFlags = %v, want %v", tc.args, got, tc.want)
		}
	}
}
