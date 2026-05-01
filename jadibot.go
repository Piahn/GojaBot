package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types/events"
)

// ═══════════════════════════════════════════════════════════════════
//  JadiBotManager — Mengelola sub-bot (bot numpang) multidevice
//
//  Setiap jadibot memiliki:
//  - whatsmeow.Client sendiri (koneksi WhatsApp terpisah)
//  - GojaEngine sendiri (JS runtime terpisah, tapi share plugins)
//  - Session tersimpan di SQLite (whatsmeow store)
//  - Metadata tersimpan di file JSON (owner, phone, keyid)
//
//  Session tidak akan hilang setelah restart karena:
//  1. whatsmeow menyimpan device keys di SQLite
//  2. JadiBotManager menyimpan metadata di JSON files
//  3. RestoreAll() di-panggil saat startup untuk reconnect semua
// ═══════════════════════════════════════════════════════════════════

type JadiBotManager struct {
	container  *sqlstore.Container
	cfg        *Config
	antiSpam   *AntiSpam
	jsDir      string
	mongoDB    *MongoManager
	bots       sync.Map // phone → *JadiBot
	sessionsDir string
}

type JadiBot struct {
	Client     *whatsmeow.Client
	Engine     *GojaEngine
	Phone      string
	OwnerJID   string
	KeyID      string
	CreatedAt  time.Time
	Status     string
}

type jadiBotSession struct {
	Phone     string `json:"phone"`
	OwnerJID  string `json:"ownerJid"`
	KeyID     string `json:"keyId"`
	CreatedAt int64  `json:"createdAt"`
	Active    bool   `json:"active"`
}

func NewJadiBotManager(container *sqlstore.Container, cfg *Config, antiSpam *AntiSpam, jsDir string, mongoDB *MongoManager) *JadiBotManager {
	sessDir := "jadibot_sessions"
	os.MkdirAll(sessDir, 0755)
	return &JadiBotManager{
		container:   container,
		cfg:         cfg,
		antiSpam:    antiSpam,
		jsDir:       jsDir,
		mongoDB:     mongoDB,
		sessionsDir: sessDir,
	}
}

// AddBot mendaftarkan sub-bot baru dan mengembalikan pairing code.
func (jm *JadiBotManager) AddBot(phone, ownerJID string) (string, string, error) {
	// Cek apakah sudah terdaftar
	if _, loaded := jm.bots.Load(phone); loaded {
		return "", "", fmt.Errorf("bot %s sudah terdaftar", phone)
	}

	// Buat device baru di SQLite store
	deviceStore := jm.container.NewDevice()
	store.DeviceProps.Os = stringPtr("GojaBot-Sub")
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_DESKTOP.Enum()

	client := whatsmeow.NewClient(deviceStore, nil)

	// Buat Goja engine terpisah untuk sub-bot ini
	engine := NewGojaEngine(client, jm.cfg, jm.jsDir, jm.mongoDB)
	if err := engine.Init(); err != nil {
		return "", "", fmt.Errorf("gagal init JS engine: %w", err)
	}
	engine.BindJadiBotManager(jm)

	// Generate key ID unik
	keyID := generateKeyID()

	bot := &JadiBot{
		Client:    client,
		Engine:    engine,
		Phone:     phone,
		OwnerJID:  ownerJID,
		KeyID:     keyID,
		CreatedAt: time.Now(),
		Status:    "pairing",
	}

	// Setup event handler
	botID := fmt.Sprintf("jadibot_%s", phone)
	client.AddEventHandler(func(rawEvt interface{}) {
		switch evt := rawEvt.(type) {
		case *events.Message:
			if !jm.antiSpam.Claim(evt.Info.ID, botID) {
				return
			}
			go func() {
				if err := engine.HandleMessage(evt); err != nil {
					logError("JADIBOT", "[%s] Error: %v", phone, err)
				}
			}()
		case *events.Connected:
			if bot.Client.Store.ID == nil {
				logInfo("JADIBOT", "[%s] Menunggu pairing...", phone)
				bot.Status = "pairing"
			} else {
				logInfo("JADIBOT", "[%s] ✅ Connected", phone)
				bot.Status = "connected"
			}
			jm.saveSession(bot)
		case *events.PairSuccess:
			logInfo("JADIBOT", "[%s] ✅ Pairing berhasil! Device: %s", phone, evt.ID.String())
			bot.Status = "connected"
			jm.saveSession(bot)
		case *events.LoggedOut:
			logWarn("JADIBOT", "[%s] Logged out", phone)
			bot.Status = "logged_out"
			jm.saveSession(bot)
		}
	})

	// Connect dan minta pairing code
	if err := client.Connect(); err != nil {
		return "", "", fmt.Errorf("gagal connect: %w", err)
	}

	code, err := client.PairPhone(context.Background(), phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
	if err != nil {
		client.Disconnect()
		return "", "", fmt.Errorf("gagal request pairing code: %w", err)
	}

	jm.bots.Store(phone, bot)
	jm.saveSession(bot)

	logInfo("JADIBOT", "Added sub-bot: %s (owner: %s, keyid: %s)", phone, ownerJID, keyID)
	return code, keyID, nil
}

// StopBot menghentikan dan menghapus sub-bot.
func (jm *JadiBotManager) StopBot(phone string) error {
	val, ok := jm.bots.Load(phone)
	if !ok {
		return fmt.Errorf("bot %s tidak ditemukan", phone)
	}
	bot := val.(*JadiBot)
	bot.Client.Disconnect()
	jm.bots.Delete(phone)
	jm.deleteSession(phone)
	logInfo("JADIBOT", "Stopped sub-bot: %s", phone)
	return nil
}

// ListBots mengembalikan semua sub-bot terdaftar.
func (jm *JadiBotManager) ListBots() []map[string]interface{} {
	var list []map[string]interface{}
	jm.bots.Range(func(key, value interface{}) bool {
		bot := value.(*JadiBot)
		groupCount := 0
		if bot.Client != nil && bot.Client.Store.ID != nil {
			groups, err := bot.Client.GetJoinedGroups(context.Background())
			if err == nil {
				groupCount = len(groups)
			}
		}
		list = append(list, map[string]interface{}{
			"phone":     bot.Phone,
			"owner":     bot.OwnerJID,
			"keyId":     bot.KeyID,
			"status":    bot.Status,
			"createdAt": bot.CreatedAt.UnixMilli(),
			"listgc":    groupCount,
		})
		return true
	})
	return list
}

// RestoreAll memulihkan semua session jadibot dari disk saat startup.
func (jm *JadiBotManager) RestoreAll(mainClient *whatsmeow.Client) {
	entries, err := os.ReadDir(jm.sessionsDir)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		data, err := os.ReadFile(filepath.Join(jm.sessionsDir, entry.Name()))
		if err != nil {
			continue
		}

		var sess jadiBotSession
		if err := json.Unmarshal(data, &sess); err != nil || !sess.Active {
			continue
		}

		logInfo("JADIBOT", "Restoring session: %s (keyid: %s)", sess.Phone, sess.KeyID)

		// Cari device yang cocok di SQLite store
		devices, err := jm.container.GetAllDevices(context.Background())
		if err != nil {
			logError("JADIBOT", "Cannot get devices: %v", err)
			continue
		}

		var deviceStore *store.Device
		for _, dev := range devices {
			if dev.ID != nil && dev.ID.User == sess.Phone {
				deviceStore = dev
				break
			}
		}

		if deviceStore == nil {
			logWarn("JADIBOT", "No device found for %s, skipping and cleaning up...", sess.Phone)
			os.Remove(filepath.Join(jm.sessionsDir, entry.Name()))
			continue
		}

		client := whatsmeow.NewClient(deviceStore, nil)
		engine := NewGojaEngine(client, jm.cfg, jm.jsDir, jm.mongoDB)
		if err := engine.Init(); err != nil {
			logError("JADIBOT", "Engine init failed for %s: %v", sess.Phone, err)
			continue
		}
		engine.BindJadiBotManager(jm)

		bot := &JadiBot{
			Client:    client,
			Engine:    engine,
			Phone:     sess.Phone,
			OwnerJID:  sess.OwnerJID,
			KeyID:     sess.KeyID,
			CreatedAt: time.UnixMilli(sess.CreatedAt),
			Status:    "restoring",
		}

		botID := fmt.Sprintf("jadibot_%s", sess.Phone)
		client.AddEventHandler(func(rawEvt interface{}) {
			switch evt := rawEvt.(type) {
			case *events.Message:
				if !jm.antiSpam.Claim(evt.Info.ID, botID) {
					return
				}
				go func() {
					if err := engine.HandleMessage(evt); err != nil {
						logError("JADIBOT", "[%s] Error: %v", sess.Phone, err)
					}
				}()
			case *events.Connected:
				bot.Status = "connected"
				logInfo("JADIBOT", "[%s] Restored & connected", sess.Phone)
			}
		})

		if err := client.Connect(); err != nil {
			logError("JADIBOT", "Reconnect failed for %s: %v", sess.Phone, err)
			continue
		}

		jm.bots.Store(sess.Phone, bot)
	}
}

// StopAll menghentikan semua sub-bot saat shutdown.
func (jm *JadiBotManager) StopAll() {
	jm.bots.Range(func(key, value interface{}) bool {
		bot := value.(*JadiBot)
		bot.Client.Disconnect()
		logInfo("JADIBOT", "Stopped: %s", bot.Phone)
		return true
	})
}

// ─── Session Persistence ───────────────────────────────────────────

func (jm *JadiBotManager) saveSession(bot *JadiBot) {
	sess := jadiBotSession{
		Phone:     bot.Phone,
		OwnerJID:  bot.OwnerJID,
		KeyID:     bot.KeyID,
		CreatedAt: bot.CreatedAt.UnixMilli(),
		Active:    true,
	}
	data, _ := json.MarshalIndent(sess, "", "  ")
	os.WriteFile(filepath.Join(jm.sessionsDir, bot.Phone+".json"), data, 0644)
}

func (jm *JadiBotManager) deleteSession(phone string) {
	os.Remove(filepath.Join(jm.sessionsDir, phone+".json"))
}

func generateKeyID() string {
	const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 7)
	for i := range b {
		b[i] = chars[time.Now().UnixNano()%int64(len(chars))]
		time.Sleep(time.Nanosecond)
	}
	return string(b)
}
