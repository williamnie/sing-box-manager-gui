package api

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDNSBootRecovery(t *testing.T) {
	for _, name := range []string{"reboot", "network delayed", "response lost", "same boot", "missing record", "missing config", "changed topology", "agent blocked", "start failed", "disabled", "full"} {
		t.Run(name, func(t *testing.T) {
			s, p, g := prepareGateway(t)
			settings := s.store.GetSettings()
			if name != "full" {
				settings.Gateway.AccessMode = "dns"
				settings.Gateway.StaticRouteConfirmed = true
			}
			if err := s.store.UpdateSettings(settings); err != nil {
				t.Fatal(err)
			}
			cookie := setup(t, s)
			if w := request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			backup := filepath.Join(s.store.GetDataDir(), "gateway-before.json")
			before, err := os.ReadFile(backup)
			if err != nil {
				t.Fatal(err)
			}
			p.running = false
			g.rebooted = true
			g.applied = false
			applies := p.applies
			settings = s.store.GetSettings()
			settings.LogLevel = "debug"
			switch name {
			case "network delayed":
				g.waitNetwork = true
			case "response lost":
				g.failAfterApply = true
			case "same boot":
				g.rebooted = false
				g.applied = true
			case "missing record":
				err = os.Remove(filepath.Join(s.store.GetDataDir(), "gateway-active.json"))
			case "missing config":
				err = os.Remove(p.path)
			case "changed topology":
				g.digest = "other"
			case "agent blocked":
				s.agent.err = errors.New("blocked")
			case "start failed":
				p.failStart = true
			case "disabled":
				settings.Gateway.Enabled = false
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = s.store.UpdateSettings(settings); err != nil {
				t.Fatal(err)
			}
			if name == "network delayed" {
				if err = s.recoverBoot(context.Background(), false, 0); err != nil || g.resumes != 2 {
					t.Fatal("retry", err)
				}
			} else {
				s.RecoverStartup(context.Background())
			}
			want := name == "reboot" || name == "network delayed" || name == "response lost"
			if p.running != want || p.applies != applies || g.applied != (want || name == "same boot") {
				t.Fatalf("process=%+v helper=%+v", p, g)
			}
			if name == "start failed" {
				if g.rollbackCount != 1 || !s.store.GetSettings().Gateway.Enabled {
					t.Fatal("failed compensation")
				}
			} else if !want && g.resumes != 0 {
				t.Fatal("unexpected resume")
			}
			after, err := os.ReadFile(backup)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("lost backup")
			}
		})
	}
}
