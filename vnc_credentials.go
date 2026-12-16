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

func tunnelVNCPasswordAAD(tunnelID string) []byte {
	return []byte(tunnelID + "\x00tunnel-vnc-password")
}

// generateManagedVNCPassword 生成 8 位高熵随机 VNC 密码（兼容标准 RFB VNCAuth 8 字节上限）。
func generateManagedVNCPassword() (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	out := make([]byte, 8)
	for i, b := range raw {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out), nil
}

func (s *Store) encryptTunnelVNCPassword(tunnelID, plain string) ([]byte, error) {
	if len(plain) > 64 {
		return nil, fmt.Errorf("VNC 密码长度不能超过 64 字节")
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, []byte(plain), tunnelVNCPasswordAAD(tunnelID)), nil
}

func (s *Store) SetTunnelVNCPassword(ctx context.Context, tunnelID, plain string) error {
	if plain == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM tunnel_vnc_passwords WHERE tunnel_id=?`, tunnelID)
		return err
	}
	sealed, err := s.encryptTunnelVNCPassword(tunnelID, plain)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO tunnel_vnc_passwords(tunnel_id,password) VALUES(?,?) ON CONFLICT(tunnel_id) DO UPDATE SET password=excluded.password`,
		tunnelID, sealed,
	)
	return err
}

func (s *Store) TunnelVNCPassword(ctx context.Context, tunnelID string) (string, error) {
	var sealed []byte
	err := s.db.QueryRowContext(ctx, `SELECT password FROM tunnel_vnc_passwords WHERE tunnel_id=?`, tunnelID).Scan(&sealed)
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
		return "", fmt.Errorf("通道 VNC 密码密文已损坏")
	}
	plain, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], tunnelVNCPasswordAAD(tunnelID))
	if err != nil {
		return "", fmt.Errorf("无法解密通道 VNC 密码")
	}
	return string(plain), nil
}

// EnsureTunnelVNCPassword 返回该通道已托管的 VNC 密码；若尚未设置则自动生成 8 位随机密码并加密存储。
func (s *Store) EnsureTunnelVNCPassword(ctx context.Context, tunnelID string) (string, error) {
	existing, err := s.TunnelVNCPassword(ctx, tunnelID)
	if err != nil {
		return "", err
	}
	if existing != "" {
		return existing, nil
	}
	generated, err := generateManagedVNCPassword()
	if err != nil {
		return "", err
	}
	if err := s.SetTunnelVNCPassword(ctx, tunnelID, generated); err != nil {
		return "", err
	}
	return generated, nil
}

// resolveTargetVNCPassword 优先返回目标自身托管的 VNC 密码；若未单独配置且绑定了通道，自动回退使用通道托管密码。
func (s *Store) resolveTargetVNCPassword(ctx context.Context, t Target) (string, error) {
	if t.HasVNCPassword {
		pwd, err := s.vncPassword(ctx, t.ID)
		if err != nil {
			return "", err
		}
		if pwd != "" {
			return pwd, nil
		}
	}
	if t.TunnelID != "" {
		return s.TunnelVNCPassword(ctx, t.TunnelID)
	}
	return "", nil
}
