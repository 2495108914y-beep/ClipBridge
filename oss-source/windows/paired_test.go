package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func phoneSample(n byte) savedPhone {
	return savedPhone{Pin: hex.EncodeToString(bytes.Repeat([]byte{n}, 32)), Name: "同名的安卓手机", Token: bytes.Repeat([]byte{n + 1}, 32)}
}
func TestPeerBookSelection(t *testing.T) {
	a, b := phoneSample(1), phoneSample(2)
	list, err := (phoneList{}).remember(a)
	if err != nil {
		t.Fatal(err)
	}
	two, err := list.remember(b)
	if err != nil {
		t.Fatal(err)
	}
	if list.Selected != a.Pin || two.Selected != b.Pin || len(two.Phones) != 2 {
		t.Fatal("one selection / immutable old state")
	}
	d := phoneSample(3).Pin
	book := phoneBook{Version: 1, Desktop: d}
	book.Routes[0] = two
	raw, err := json.Marshal(book)
	if err != nil {
		t.Fatal(err)
	}
	var reload phoneBook
	if json.Unmarshal(raw, &reload) != nil || !reload.valid(d) || reload.valid(a.Pin) || reload.Routes[2].Selected != "" {
		t.Fatal("restore")
	}
	removed := reload.Routes[0].forget()
	if !removed.Bound || removed.Selected != "" || len(removed.Phones) != 1 || removed.Phones[0].Pin != a.Pin {
		t.Fatal("removal must not fail over")
	}
	gate := deviceGate{expected: a.Pin}
	if gate.permits("") || gate.permits(b.Pin) || !gate.permits(a.Pin) {
		t.Fatal("not pinned")
	}
	gate = deviceGate{legacy: true}
	if !gate.permits("") {
		t.Fatal("legacy migration")
	}
	gate.pending = &peer{}
	if gate.permits("") {
		t.Fatal("legacy takeover")
	}
	gate.expected = a.Pin
	if gate.permits("") || gate.permits(b.Pin) {
		t.Fatal("legacy re-entry after upgrade")
	}
}
func TestPeerBookBounds(t *testing.T) {
	var list phoneList
	for i := 1; i <= phoneLimit; i++ {
		next, err := list.remember(phoneSample(byte(i)))
		if err != nil {
			t.Fatal(err)
		}
		list = next
	}
	if _, err := list.remember(phoneSample(99)); err == nil {
		t.Fatal("list over capacity")
	}
	bad := phoneSample(1)
	bad.Token = phoneSample(2).Token
	if _, err := list.remember(bad); err == nil {
		t.Fatal("shared secret across two profiles")
	}
	bad = phoneSample(1)
	bad.Name = "unsafe\nname"
	if _, err := list.remember(bad); err == nil {
		t.Fatal("unsafe display label")
	}
	list.Selected = phoneSample(99).Pin
	if list.valid() {
		t.Fatal("selection not in saved set")
	}
}
func TestPeerRouteBoundProof(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(blob)
	pin := hex.EncodeToString(h[:])
	cert, nonce := phoneSample(8).Pin, phoneSample(9).Pin
	// Encoded exactly as Android PeerIdentity.sign does, independently of the verifier.
	input := sha256.Sum256([]byte("ClipBridge.PeerSelection.1\n" + cert + "\nLAN\n" + nonce + "\n" + pin))
	sig, err := ecdsa.SignASN1(rand.Reader, key, input[:])
	if err != nil {
		t.Fatal(err)
	}
	proof := frame{T: "device_identity", DeviceKey: base64.StdEncoding.EncodeToString(blob), DeviceSignature: base64.StdEncoding.EncodeToString(sig)}
	if verifyDeviceProof(cert, "LAN", nonce, proof) != pin {
		t.Fatal("correct proof rejected")
	}
	if verifyDeviceProof(cert, "VPN", nonce, proof) != "" || verifyDeviceProof(cert, "LAN", cert, proof) != "" || verifyDeviceProof(nonce, "LAN", nonce, proof) != "" {
		t.Fatal("stale or cross-route proof")
	}
	proof.T = "file_identity"
	if verifyDeviceProof(cert, "LAN", nonce, proof) != "" {
		t.Fatal("cross-purpose proof")
	}
}
