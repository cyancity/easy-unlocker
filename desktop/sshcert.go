package main

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	defaultCertTTLSeconds = 300
	maxCertTTLSeconds     = 86400
)

// buildSignedCert 用选中条目里存的 CA 私钥给请求方公钥签一张用户证书，返回 authorized_keys 一行。
// 与手机端 SshCert.signUser 同形状：回拨 120 秒吸收时钟差、默认五项 permit 扩展、
// KeyId 为 easy-unlocker/<request_id>。CA 私钥只在内存里过路，绝不放进回包。
func buildSignedCert(v *vault, target *pendingView, itemName string) ([]byte, error) {
	name := strings.TrimSpace(itemName)
	if name == "" {
		name = target.Item
	}
	item := v.matchItem(name)
	if item == nil {
		return nil, errors.New("库里找不到这条凭据")
	}
	caPEM := strings.TrimSpace(item.Note)
	if caPEM == "" {
		caPEM = strings.TrimSpace(item.Secret)
	}
	ca, err := parseEd25519CASigner(caPEM)
	if err != nil {
		return nil, errors.New("这条不是 OpenSSH ed25519 私钥，换一条当 CA")
	}
	return signSSHCert(ca, target)
}

func parseEd25519CASigner(pemText string) (ssh.Signer, error) {
	if strings.TrimSpace(pemText) == "" {
		return nil, errors.New("empty private key")
	}
	signer, err := ssh.ParsePrivateKey([]byte(pemText))
	if err != nil {
		return nil, err
	}
	if signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
		return nil, errors.New("not an ed25519 key")
	}
	return signer, nil
}

func signSSHCert(ca ssh.Signer, target *pendingView) ([]byte, error) {
	principal := strings.TrimSpace(target.SSHUser)
	if principal == "" {
		return nil, errors.New("这次 sign 请求没带用户名，没法签")
	}
	subjectLine := strings.TrimSpace(target.PublicKey)
	if subjectLine == "" {
		return nil, errors.New("这次 sign 请求没带公钥，没法签")
	}
	subject, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(subjectLine))
	if err != nil || len(strings.TrimSpace(string(rest))) != 0 {
		return nil, errors.New("这次 sign 请求的公钥无法解析")
	}
	ttl := target.CertTTL
	if ttl <= 0 {
		ttl = defaultCertTTLSeconds
	}
	if ttl > maxCertTTLSeconds {
		return nil, errors.New("证书有效期超过上限")
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, errors.New("签发失败")
	}
	var serialBytes [8]byte
	if _, err := rand.Read(serialBytes[:]); err != nil {
		return nil, errors.New("签发失败")
	}
	now := time.Now()
	cert := &ssh.Certificate{
		Nonce:           nonce,
		Key:             subject,
		Serial:          binary.BigEndian.Uint64(serialBytes[:]),
		CertType:        ssh.UserCert,
		KeyId:           "easy-unlocker/" + target.RequestID,
		ValidPrincipals: []string{principal},
		ValidAfter:      uint64(now.Add(-120 * time.Second).Unix()),
		ValidBefore:     uint64(now.Add(time.Duration(ttl) * time.Second).Unix()),
		Permissions: ssh.Permissions{Extensions: map[string]string{
			"permit-X11-forwarding":   "",
			"permit-agent-forwarding": "",
			"permit-port-forwarding":  "",
			"permit-pty":              "",
			"permit-user-rc":          "",
		}},
	}
	if err := cert.SignCert(rand.Reader, ca); err != nil {
		return nil, errors.New("签发失败")
	}
	return ssh.MarshalAuthorizedKey(cert), nil
}
