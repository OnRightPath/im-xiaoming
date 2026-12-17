//go:build !linux

package workspace

import (
	"errors"
	"im-xiaoming/internal/kernel/tenant"
)

func (m *Manager) Trash(tc *tenant.Context, dir, path, token string) (string, error) {
	return "", errors.New("reversible file deletion requires the Linux server")
}
