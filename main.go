/*
 * GojaBot - Bot WhatsApp yang mengimplementasi Golang x Javascript
 * Copyright (C) 2026 Shirayukino Software
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	_ "modernc.org/sqlite"
)

var startTime = time.Now()

// ═══════════════════════════════════════════════════════════════════
//  GojaBot — WhatsApp Bot Hybrid Architecture (Go + Goja JS)
//
//  Arsitektur:
//  1. Go menangani socket WhatsApp via whatsmeow (langsung, tanpa HTTP)
//  2. Go meneruskan pesan ke handler.js yang dieksekusi oleh Goja VM
//  3. JS memproses logic fitur (serialize, routing, plugins)
//  4. Plugin memanggil fungsi Go yang di-bind ke JS (conn.sendMessage, dll)
//  5. Eksekusi kembali ke Go secara native — zero network overhead
// ═══════════════════════════════════════════════════════════════════

// Config menyimpan semua konfigurasi bot dari environment variables.
type Config struct {
	BotName      string
	Prefix       string
	OwnerNumbers []string // Multi-owner support
	OwnerName    string
	InstanceID   string
	AntiSpamTTL  int

	// MongoDB
	MongoLocalURI string
	MongoLocalDB  string
	MongoCloudURI string
	MongoCloudDB  string
}

// loadConfig membaca konfigurasi dari .env file.
func loadConfig() *Config {
	_ = godotenv.Load()

	ttl, _ := strconv.Atoi(getEnv("ANTISPAM_TTL_MS", "5000"))

	// Parse multi-owner: "628xxx,628yyy,628zzz" → []string
	ownerRaw := getEnv("OWNER_NUMBER", "")
	var owners []string
	for _, num := range strings.Split(ownerRaw, ",") {
		num = strings.TrimSpace(num)
		if num != "" {
			owners = append(owners, num)
		}
	}

	return &Config{
		BotName:      getEnv("BOT_NAME", "GojaBot"),
		Prefix:       getEnv("BOT_PREFIX", "."),
		OwnerNumbers: owners,
		OwnerName:    getEnv("OWNER_NAME", "Owner"),
		InstanceID:   getEnv("BOT_INSTANCE_ID", "bot-main"),
		AntiSpamTTL:  ttl,

		MongoLocalURI: getEnv("MONGO_LOCAL_URI", ""),
		MongoLocalDB:  getEnv("MONGO_LOCAL_DB", "gojabot_local"),
		MongoCloudURI: getEnv("MONGO_CLOUD_URI", ""),
		MongoCloudDB:  getEnv("MONGO_CLOUD_DB", "gojabot_cloud"),
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	// ─── Load Configuration ────────────────────────────────────────
	cfg := loadConfig()

	logInfo("INIT", "═══════════════════════════════════════")
	logInfo("INIT", "  %s — WhatsApp Bot (Go + Goja)", cfg.BotName)
	logInfo("INIT", "  Prefix: %s", cfg.Prefix)
	logInfo("INIT", "  Owners: %s", strings.Join(cfg.OwnerNumbers, ", "))
	logInfo("INIT", "  Instance: %s", cfg.InstanceID)
	logInfo("INIT", "═══════════════════════════════════════")

	// ─── SQLite Store untuk Session WhatsApp ───────────────────────
	// whatsmeow menyimpan device session (keys, identity) di SQLite.
	// Ini memastikan bot tidak perlu scan ulang QR setelah restart.
	exPath, _ := os.Executable()
	dbPath := filepath.Join(filepath.Dir(exPath), "store.db")
	// Jika executable di /tmp (go run), gunakan working directory
	if strings.Contains(dbPath, "/tmp") {
		dbPath = "store.db"
	}

	storeDB, err := sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)", dbPath))
	if err != nil {
		logError("STORE", "Gagal membuka SQLite: %v", err)
		os.Exit(1)
	}
	storeDB.SetMaxOpenConns(1) // SQLite hanya mendukung 1 writer
	defer storeDB.Close()

	container := sqlstore.NewWithDB(storeDB, "sqlite", nil)
	if err = container.Upgrade(context.Background()); err != nil {
		logError("STORE", "Gagal upgrade schema SQLite: %v", err)
		os.Exit(1)
	}
	logInfo("STORE", "SQLite session store initialized: %s", dbPath)

	// ─── MongoDB ───────────────────────────────────────────────────
	mongoDB := NewMongoManager(cfg)
	if err := mongoDB.Connect(); err != nil {
		logWarn("MONGO", "MongoDB connection failed: %v (bot will work without DB)", err)
	} else {
		logInfo("MONGO", "MongoDB connected (local: %s, cloud: %s)", cfg.MongoLocalDB, cfg.MongoCloudDB)
	}
	defer mongoDB.Disconnect()

	// ─── Anti-Spam ─────────────────────────────────────────────────
	// Shared antar bot utama dan semua jadibot.
	// Mencegah multiple bot merespon command yang sama di grup yang sama.
	antiSpam := NewAntiSpam(time.Duration(cfg.AntiSpamTTL) * time.Millisecond)
	defer antiSpam.Stop()
	logInfo("ANTISPAM", "Multi-bot anti-spam aktif (TTL: %dms)", cfg.AntiSpamTTL)

	// ─── Inisialisasi Device WhatsApp ──────────────────────────────
	// Cek apakah sudah ada session tersimpan di SQLite.
	// Jika belum, buat device baru dan minta pairing code.
	deviceStore, err := container.GetFirstDevice(context.Background())
	if err != nil {
		logWarn("DEVICE", "Tidak ada device tersimpan, membuat device baru...")
		deviceStore = container.NewDevice()
	}

	// Set device properties agar tampil sebagai desktop client
	store.DeviceProps.Os = stringPtr("GojaBot")
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_DESKTOP.Enum()

	// ─── Buat WhatsApp Client ──────────────────────────────────────
	client := whatsmeow.NewClient(deviceStore, nil)

	// ─── Goja JS Engine ────────────────────────────────────────────
	// Engine ini menjembatani Go dan JavaScript.
	// Semua fungsi Go (sendMessage, downloadMedia, dll) di-bind ke namespace JS.
	jsDir := "js"
	if _, err := os.Stat(jsDir); os.IsNotExist(err) {
		// Cek relatif dari executable
		jsDir = filepath.Join(filepath.Dir(exPath), "js")
	}

	engine := NewGojaEngine(client, cfg, jsDir, mongoDB)
	if err := engine.Init(); err != nil {
		logError("GOJA", "Gagal inisialisasi Goja engine: %v", err)
		os.Exit(1)
	}
	logInfo("GOJA", "JavaScript engine initialized (plugins: %s)", filepath.Join(jsDir, "plugins"))
	
	// Start file watcher for hot reloading
	engine.AutoReloadPlugins()

	// ─── JadiBot Manager ───────────────────────────────────────────
	jadiBotMgr := NewJadiBotManager(container, cfg, antiSpam, jsDir, mongoDB)
	engine.BindJadiBotManager(jadiBotMgr)
	logInfo("JADIBOT", "JadiBot manager initialized")

	// ─── Event Handler ─────────────────────────────────────────────
	// Ini adalah jantung bot: setiap pesan masuk dari WhatsApp socket
	// di-forward ke Goja VM untuk diproses oleh handler.js
	client.AddEventHandler(func(rawEvt interface{}) {
		switch evt := rawEvt.(type) {
		case *events.Message:
			// ── Anti-Spam: hanya 1 bot yang merespon ──
			msgID := evt.Info.ID
			if !antiSpam.Claim(msgID, cfg.InstanceID) {
				return // Pesan sudah di-claim oleh bot lain
			}

			// ── Forward ke Goja VM ──
			// Go mengkonversi event whatsmeow → JS object (serialize)
			// lalu memanggil handleMessage() di handler.js
			go func() {
				if err := engine.HandleMessage(evt); err != nil {
					logError("HANDLER", "Error processing message: %v", err)
				}
			}()

		case *events.Connected:
			logInfo("WA", "✅ Terhubung ke WhatsApp!")

		case *events.LoggedOut:
			logWarn("WA", "⚠️ Logged out dari WhatsApp. Hapus store.db dan restart untuk login ulang.")

		case *events.PairSuccess:
			logInfo("WA", "✅ Pairing berhasil! Device: %s", evt.ID.String())

		case *events.StreamReplaced:
			logWarn("WA", "⚠️ Stream replaced — koneksi diambil alih oleh device lain")
		}
	})

	// ─── Koneksi ke WhatsApp ───────────────────────────────────────
	if client.Store.ID == nil {
		// Belum ada session → minta pairing code
		logInfo("WA", "Belum ada session. Meminta pairing code...")

		if len(cfg.OwnerNumbers) == 0 {
			logError("WA", "OWNER_NUMBER belum diset di .env! Tidak bisa request pairing code.")
			os.Exit(1)
		}

		// Gunakan owner pertama untuk pairing
		pairingPhone := cfg.OwnerNumbers[3]
		logInfo("WA", "Requesting pairing code untuk: %s", pairingPhone)

		if err := client.Connect(); err != nil {
			logError("WA", "Gagal connect: %v", err)
			os.Exit(1)
		}

		// Request pairing code dari WhatsApp
		code, err := client.PairPhone(
			context.Background(),
			pairingPhone,
			true, // show push notification on phone
			whatsmeow.PairClientChrome,
			"Chrome (Linux)",
		)
		if err != nil {
			logError("WA", "Gagal mendapatkan pairing code: %v", err)
			os.Exit(1)
		}

		logInfo("WA", "══════════════════════════════════════")
		logInfo("WA", "  🔑 PAIRING CODE: %s", code)
		logInfo("WA", "══════════════════════════════════════")
		logInfo("WA", "  Masukkan kode di atas pada WhatsApp:")
		logInfo("WA", "  Settings → Linked Devices → Link a Device")
		logInfo("WA", "══════════════════════════════════════")

	} else {
		// Sudah ada session → langsung reconnect
		logInfo("WA", "Session ditemukan. Menghubungkan kembali...")
		if err := client.Connect(); err != nil {
			logError("WA", "Gagal reconnect: %v", err)
			os.Exit(1)
		}
	}

	// ─── Restore JadiBot Sessions ──────────────────────────────────
	jadiBotMgr.RestoreAll(client)

	// ─── Graceful Shutdown ─────────────────────────────────────────
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	logInfo("BOT", "%s siap menerima pesan! (Ctrl+C untuk berhenti)", cfg.BotName)

	<-sigCh
	logInfo("SHUTDOWN", "Shutting down gracefully...")

	client.Disconnect()
	jadiBotMgr.StopAll()
	logInfo("SHUTDOWN", "Goodbye! 👋")
}

// ─── Logging Helpers ───────────────────────────────────────────────

func logInfo(tag, format string, args ...interface{}) {
	ts := time.Now().Format("2006-01-02 15:04:05")
	msg := fmt.Sprintf(format, args...)
	fmt.Printf("\033[32m[%s] [%s]\033[0m %s\n", ts, tag, msg)
}

func logWarn(tag, format string, args ...interface{}) {
	ts := time.Now().Format("2006-01-02 15:04:05")
	msg := fmt.Sprintf(format, args...)
	fmt.Printf("\033[33m[%s] [%s]\033[0m %s\n", ts, tag, msg)
}

func logError(tag, format string, args ...interface{}) {
	ts := time.Now().Format("2006-01-02 15:04:05")
	msg := fmt.Sprintf(format, args...)
	fmt.Printf("\033[31m[%s] [%s]\033[0m %s\n", ts, tag, msg)
}

// stringPtr returns a pointer to a string.
func stringPtr(s string) *string {
	return &s
}

// ─── Utility: JID Helpers ──────────────────────────────────────────

// phoneToJID mengkonversi nomor telepon (misal "6281234567890") ke WhatsApp JID.
func phoneToJID(phone string) types.JID {
	return types.NewJID(phone, types.DefaultUserServer)
}
