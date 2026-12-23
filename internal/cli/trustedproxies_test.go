package cli

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/chr0nzz/tm-cli/internal/installer"
)

func typeKeys(keys ...string) io.Reader {
	r, w := io.Pipe()
	go func() {
		for _, k := range keys {
			time.Sleep(150 * time.Millisecond)
			if _, err := w.Write([]byte(k)); err != nil {
				return
			}
		}
		time.Sleep(2 * time.Second)
		w.Close()
	}()
	return r
}

func TestProxiesPrompt(t *testing.T) {
	detected := installer.ProxiesQuestion{Detected: "172.18.0.0/16"}
	cases := []struct {
		name   string
		q      installer.ProxiesQuestion
		keys   []string
		choice installer.ProxiesChoice
		custom string
	}{
		{"enter keeps the current behaviour", detected, []string{"\r"}, installer.ProxiesKeep, ""},
		{"enter keeps it without a detected value", installer.ProxiesQuestion{}, []string{"\r"}, installer.ProxiesKeep, ""},
		{"up picks the detected value", detected, []string{"k", "\r"}, installer.ProxiesDetected, ""},
		{"ignore is last", detected, []string{"j", "j", "\r"}, installer.ProxiesIgnore, ""},
		{"own list", detected, []string{"j", "\r", "100.64.0.5,192.168.1.0/24", "\r"}, installer.ProxiesCustom, "100.64.0.5,192.168.1.0/24"},
		{"a bad list is asked again", detected, []string{"j", "\r", "0.0.0.0/0", "\r", strings.Repeat("\x7f", 9), "100.64.0.5", "\r"}, installer.ProxiesCustom, "100.64.0.5"},
	}
	type answer struct {
		choice installer.ProxiesChoice
		custom string
		err    error
	}
	for _, c := range cases {
		done := make(chan answer, 1)
		go func() {
			choice, custom, err := askProxiesWith(typeKeys(c.keys...), io.Discard, c.q)
			done <- answer{choice, custom, err}
		}()
		select {
		case got := <-done:
			if got.err != nil || got.choice != c.choice || got.custom != c.custom {
				t.Errorf("%s: got %d %q %v", c.name, got.choice, got.custom, got.err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s: the prompt is still waiting", c.name)
		}
	}
}

func TestProxiesPromptAbort(t *testing.T) {
	if _, _, err := askProxiesWith(typeKeys("\x03"), io.Discard, installer.ProxiesQuestion{}); !errors.Is(err, installer.ErrAborted) {
		t.Fatalf("err %v", err)
	}
}

func TestProxiesPromptOptions(t *testing.T) {
	with := proxiesOptions(installer.ProxiesQuestion{Detected: "172.18.0.0/16"})
	without := proxiesOptions(installer.ProxiesQuestion{})
	if len(with) != 4 || len(without) != 3 || with[0].Value != installer.ProxiesDetected || !strings.Contains(with[0].Key, "172.18.0.0/16") {
		t.Fatalf("options %+v / %+v", with, without)
	}
	for _, opts := range [][]string{{with[1].Key, with[2].Key, with[3].Key}, {without[0].Key, without[1].Key, without[2].Key}} {
		if opts[0] != proxiesKeepLabel || opts[1] != proxiesCustomLabel || opts[2] != proxiesIgnoreLabel {
			t.Fatalf("order %v", opts)
		}
	}
}
