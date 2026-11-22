package e2ehost

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Keys are the throwaway ed25519 host and user keys of one run. They live
// only in memory and in the contract line.
type Keys struct {
	host    ssh.Signer
	userPEM string
	userPub ssh.PublicKey
}

// NewKeys generates a host key and a user key.
func NewKeys() (*Keys, error) {
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	host, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		return nil, err
	}
	userPubRaw, userPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(userPriv, "")
	if err != nil {
		return nil, err
	}
	userPub, err := ssh.NewPublicKey(userPubRaw)
	if err != nil {
		return nil, err
	}
	return &Keys{host: host, userPEM: string(pem.EncodeToMemory(block)), userPub: userPub}, nil
}

// HostKeyLine is the host key as "ssh-ed25519 AAAA...", with no comment and
// no newline: one known-hosts style entry.
func (k *Keys) HostKeyLine() string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k.host.PublicKey())))
}

// UserKeyPEM is the user's private key as OpenSSH PEM text.
func (k *Keys) UserKeyPEM() string { return k.userPEM }

// HostFingerprint is the host key's SHA256 fingerprint ("SHA256:...").
func (k *Keys) HostFingerprint() string { return ssh.FingerprintSHA256(k.host.PublicKey()) }
