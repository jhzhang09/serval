package engine

import (
	"slices"
	"testing"
)

func TestParseTailscaleStatusJSON(t *testing.T) {
	raw := []byte(`{
		"BackendState": "Running",
		"Self": {
			"ID": "self-1",
			"HostName": "macbook",
			"DNSName": "macbook.tail123.ts.net.",
			"TailscaleIPs": ["fd7a:115c::1", "100.64.0.1"],
			"OS": "macOS",
			"Online": true
		},
		"Peer": {
			"k1": {
				"ID": "peer-off",
				"HostName": "alpha-box",
				"DNSName": "alpha.tail123.ts.net.",
				"TailscaleIPs": ["100.64.0.2"],
				"OS": "linux",
				"Online": false,
				"Tags": ["tag:dev"]
			},
			"k2": {
				"ID": "peer-z",
				"HostName": "z-web",
				"DNSName": "z-web.tail123.ts.net.",
				"TailscaleIPs": ["fd7a:115c::3", "100.64.0.3"],
				"OS": "linux",
				"Online": true
			},
			"k3": {
				"ID": "peer-a",
				"HostName": "A-db",
				"DNSName": "a-db.tail123.ts.net.",
				"TailscaleIPs": ["fd7a:115c::4"],
				"OS": "windows",
				"Online": true
			},
			"k4": {
				"ID": "self-1",
				"HostName": "macbook",
				"DNSName": "macbook.tail123.ts.net.",
				"TailscaleIPs": ["100.64.0.1"],
				"OS": "macOS",
				"Online": true
			}
		}
	}`)
	st, err := ParseTailscaleStatusJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if st.BackendState != "Running" {
		t.Fatalf("BackendState = %q, want Running", st.BackendState)
	}
	if st.Self == nil || st.Self.TailscaleIP != "100.64.0.1" || st.Self.DNSName != "macbook.tail123.ts.net" || st.Self.Distro != "macos" {
		t.Fatalf("unexpected Self: %+v", st.Self)
	}
	if len(st.Peers) != 3 {
		t.Fatalf("len(Peers) = %d, want 3 (self excluded)", len(st.Peers))
	}
	// 在线优先，主机名不区分大小写排序：A-db -> z-web -> alpha-box
	if st.Peers[0].HostName != "A-db" || st.Peers[0].TailscaleIP != "fd7a:115c::4" || st.Peers[0].Distro != "windows" {
		t.Fatalf("Peers[0] = %+v", st.Peers[0])
	}
	if st.Peers[1].HostName != "z-web" || st.Peers[1].TailscaleIP != "100.64.0.3" || st.Peers[1].DNSName != "z-web.tail123.ts.net" {
		t.Fatalf("Peers[1] = %+v", st.Peers[1])
	}
	if st.Peers[2].HostName != "alpha-box" || st.Peers[2].Online || !slices.Equal(st.Peers[2].Tags, []string{"tag:dev"}) {
		t.Fatalf("Peers[2] = %+v", st.Peers[2])
	}
}

func TestParseTailscaleStatusJSONNonRunningAndInvalid(t *testing.T) {
	st, err := ParseTailscaleStatusJSON([]byte(`{"BackendState":"Stopped","Peer":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if st.BackendState != "Stopped" || len(st.Peers) != 0 {
		t.Fatalf("unexpected status: %+v", st)
	}
	if _, err := ParseTailscaleStatusJSON([]byte(`{not json`)); err == nil {
		t.Fatal("expected error on invalid JSON")
	}
}
