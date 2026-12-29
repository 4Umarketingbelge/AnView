package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type Config struct {
	Code      string `json:"code"`
	KeepAwake bool   `json:"keepAwake"`
	TrayHint  bool   `json:"trayHint"`
}

var (
	cfg   Config
	cfgMu sync.Mutex
)

func cfgPath() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, "AnView", "config.json")
}

func loadConfig() {
	cfg = Config{KeepAwake: true}
	if b, err := os.ReadFile(cfgPath()); err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	if len(normCode(cfg.Code)) != 16 {
		cfg.Code = newCode()
		saveConfig()
	}
}

func saveConfig() {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	_ = os.MkdirAll(filepath.Dir(cfgPath()), 0o700)
	_ = os.WriteFile(cfgPath(), b, 0o600)
}

// 32 знака без похожих друг на друга (0/O, 1/I/L): 16 знаков = 80 бит.
const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func newCode() string {
	out := make([]byte, 0, 16)
	b := make([]byte, 1)
	for len(out) < 16 {
		if _, err := rand.Read(b); err != nil {
			panic(err)
		}
		v := int(b[0] & 31)
		if v < len(alphabet) {
			out = append(out, alphabet[v])
		}
	}
	return string(out)
}

func normCode(s string) string {
	var sb strings.Builder
	for _, r := range strings.ToUpper(s) {
		if strings.ContainsRune(alphabet, r) {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func prettyCode(s string) string {
	var p []string
	for i := 0; i+4 <= len(s); i += 4 {
		p = append(p, s[i:i+4])
	}
	return strings.Join(p, "-")
}

func currentCode() string { cfgMu.Lock(); defer cfgMu.Unlock(); return cfg.Code }

func secret() []byte {
	h := sha256.Sum256([]byte("anview-secret:" + currentCode()))
	return h[:]
}

// Открытый идентификатор ПК: по нему приложение узнаёт свой компьютер в сети.
func pcID() string {
	h := sha256.Sum256([]byte("anview-id:" + currentCode()))
	return hex.EncodeToString(h[:6])
}
