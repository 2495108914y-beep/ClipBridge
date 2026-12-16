package main

import (
	"encoding/json"
	"testing"
)

func TestSeparateConnectionPreferences(t *testing.T) {
	for _, row := range []struct {
		config string
		mode   int
	}{
		{"{}", networkLAN},
		{"{\"RelayMode\":true}", networkRelay},
		{"{\"VPNAdapter\":\"demo\",\"VPNLocal\":\"100.80.1.2\",\"VPNPhone\":\"100.80.1.3\"}", networkLAN},
		{"{\"VPNMode\":true,\"ResumeLAN\":true}", networkVPN},
		{"{\"RelayMode\":true,\"VPNMode\":true}", networkInvalid},
	} {
		var prefs preferences
		if json.Unmarshal([]byte(row.config), &prefs) != nil || prefs.networkMode() != row.mode {
			t.Fatalf("unexpected connection mode for %s", row.config)
		}
	}
}

func TestVPNPairHasNoAndroidOrRelayCredentials(t *testing.T) {
	id, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	_, v := testVPNFabric(port)
	a := ui{id: id, activeVPN: v, srv: &server{}, prefs: preferences{VPNMode: true, VPNPhone: v.phone.String()}}
	uri := a.pairingURI()
	if uri != id.vpnURI(v.local) {
		t.Fatal("VPN pairing did not use only the active Windows endpoint identity")
	}
	a.srv = nil
	if a.pairingURI() != "" {
		t.Fatal("paused instance exposed VPN pairing")
	}
}
