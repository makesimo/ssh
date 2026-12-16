package gateway

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
)

func vncPasswordAAD(targetID string) []byte {
	return []byte(targetID + "\x00vnc-password")
}

func (s *Store) encryptVNCPassword(targetID, plain string) ([]byte, error) {
	if len(plain) > 256 {
		return nil, fmt.Errorf("VNC 密码长度不能超过 256 字节")
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, []byte(plain), vncPasswordAAD(targetID)), nil
}

func (s *Store) vncPassword(ctx context.Context, targetID string) (string, error) {
	var sealed []byte
	err := s.db.QueryRowContext(ctx, `SELECT password FROM vnc_passwords WHERE target_id=?`, targetID).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return "", err
	}
	if len(sealed) < aead.NonceSize() {
		return "", fmt.Errorf("VNC 密码密文已损坏")
	}
	plain, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], vncPasswordAAD(targetID))
	if err != nil {
		return "", fmt.Errorf("无法解密 VNC 密码")
	}
	return string(plain), nil
}
