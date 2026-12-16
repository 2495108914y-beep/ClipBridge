package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
)

// This optional possession proof is only for file receipts on one paired TLS
// connection. It never authorizes by itself; a local grant pins this SPKI.
// Existing peers that don't negotiate it retain the manual flow.
func (s *server) acknowledgeFiles(p *peer, hi, ok frame, r *bufio.Reader) bool {
	if hi.FileTrust != 1 || !p.fileV2 {
		return p.write(encodeFrame(ok))
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return false
	}
	ok.FileTrust = 1
	ok.FileNonce = hex.EncodeToString(nonce[:])
	if !p.write(encodeFrame(ok)) {
		return false
	}
	proof, err := readFrame(r, 2048)
	if err != nil || proof.T != "file_identity" {
		return false
	}
	if proof.FileKey == "" && proof.FileSignature == "" {
		return true
	} // KeyStore unavailable
	der, err := base64.StdEncoding.Strict().DecodeString(proof.FileKey)
	if err != nil || len(der) > 128 {
		return false
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return false
	}
	key, good := pub.(*ecdsa.PublicKey)
	if !good || key.Curve != elliptic.P256() {
		return false
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(proof.FileSignature)
	if err != nil || len(sig) > 80 {
		return false
	}
	leaf := sha256.Sum256(s.cfg.Certificates[0].Certificate[0])
	phone := sha256.Sum256(der)
	signed := "ClipBridge.FileReceive.Device.1\n" + hex.EncodeToString(leaf[:]) + "\n" + ok.FileNonce + "\n" + hex.EncodeToString(phone[:])
	challenge := sha256.Sum256([]byte(signed))
	if !ecdsa.VerifyASN1(key, challenge[:], sig) {
		return false
	}
	p.filePhonePin = hex.EncodeToString(phone[:])
	return true
}
