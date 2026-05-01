package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/fsnotify/fsnotify"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mongodb.org/mongo-driver/bson"
	"google.golang.org/protobuf/proto"
)

// ═══════════════════════════════════════════════════════════════════
//  GojaEngine — Jembatan antara Go (whatsmeow) dan JavaScript (Goja)
//
//  CARA KERJA MEMORY BRIDGING:
//  1. Go menerima event whatsmeow (struct Go native)
//  2. Go mengkonversi struct → map[string]interface{} (serialize)
//  3. Goja mengkonversi map → JS Object secara otomatis
//  4. JS memanggil fungsi Go yang di-bind (conn.sendMessage, dll)
//  5. Goja mengkonversi JS arguments → Go types secara otomatis
//  6. Go mengeksekusi whatsmeow API dan return hasilnya
//
//  TIDAK ADA serialisasi JSON, HTTP, atau IPC.
//  Semua transfer data terjadi di shared memory dalam 1 proses.
// ═══════════════════════════════════════════════════════════════════

type GojaEngine struct {
	vm      *goja.Runtime
	client  *whatsmeow.Client
	cfg     *Config
	jsDir   string
	mongoDB *MongoManager
	mu      sync.Mutex // Melindungi akses ke Goja VM yang tidak thread-safe

	// Cache untuk handler function dari JS
	handleMessageFn goja.Callable
}

func NewGojaEngine(client *whatsmeow.Client, cfg *Config, jsDir string, mongoDB *MongoManager) *GojaEngine {
	return &GojaEngine{
		client:  client,
		cfg:     cfg,
		jsDir:   jsDir,
		mongoDB: mongoDB,
	}
}

// Init menginisialisasi Goja VM, bind semua fungsi Go, dan load handler.js
func (e *GojaEngine) Init() error {
	e.vm = goja.New()
	e.vm.SetFieldNameMapper(goja.UncapFieldNameMapper())

	// ── Bind utility functions ──
	e.vm.Set("log", e.jsLog)
	e.vm.Set("readDir", e.jsReadDir)
	e.vm.Set("readFile", e.jsReadFile)
	e.vm.Set("getPluginDir", func() string {
		abs, _ := filepath.Abs(filepath.Join(e.jsDir, "plugins"))
		return abs
	})

	// ── Bind evalJS — eksekusi kode JS di dalam Goja VM ──
	// Digunakan oleh plugin ec/eval (owner only)
	// Arg 0: code string
	// Arg 1: context object (opsional) — property-nya di-inject sebagai global sementara
	//         misal: evalJS("msg.from", {msg: msg, conn: conn})
	//         → msg dan conn bisa diakses di dalam kode yang di-eval
	// Mengembalikan { result: string, error: string, time: number }
	e.vm.Set("evalJS", func(call goja.FunctionCall) goja.Value {
		code := call.Argument(0).String()
		ctx := call.Argument(1)

		// Simpan nilai global asli sebelum inject context
		// Ini penting karena conn, db, dll sudah ada sebagai global binding
		// Jika kita tidak restore, cleanup akan menghancurkannya
		originals := make(map[string]goja.Value)
		var ctxKeys []string

		if ctx != nil && !goja.IsUndefined(ctx) && !goja.IsNull(ctx) {
			ctxObj := ctx.ToObject(e.vm)
			ctxKeys = ctxObj.Keys()
			for _, key := range ctxKeys {
				originals[key] = e.vm.Get(key) // Simpan nilai asli
				e.vm.Set(key, ctxObj.Get(key))  // Inject context
			}
		}

		start := time.Now()

		// Coba evaluasi sebagai expression dulu (seperti REPL)
		val, err := e.vm.RunString(fmt.Sprintf("(%s)", code))
		if err != nil {
			// Fallback: evaluasi sebagai statement
			val, err = e.vm.RunString(code)
		}

		elapsed := time.Since(start).Milliseconds()

		// Restore: kembalikan nilai global asli
		for _, key := range ctxKeys {
			if orig, exists := originals[key]; exists && orig != nil && !goja.IsUndefined(orig) {
				e.vm.Set(key, orig) // Restore ke nilai asli
			} else {
				e.vm.Set(key, goja.Undefined()) // Hanya undefined-kan jika memang belum ada
			}
		}

		if err != nil {
			return e.vm.ToValue(map[string]interface{}{
				"result": "",
				"error":  err.Error(),
				"time":   elapsed,
			})
		}

		// Format output — gunakan JSON.stringify jika object/array
		result := ""
		if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
			exported := val.Export()
			// Cek apakah ini tipe kompleks (map, slice) → JSON stringify
			switch exported.(type) {
			case map[string]interface{}, []interface{}:
				jsonFn, ok := goja.AssertFunction(e.vm.Get("JSON").ToObject(e.vm).Get("stringify"))
				if ok {
					jsonVal, jsonErr := jsonFn(goja.Undefined(), val, goja.Null(), e.vm.ToValue(2))
					if jsonErr == nil {
						result = jsonVal.String()
					} else {
						result = fmt.Sprintf("%v", exported)
					}
				} else {
					result = fmt.Sprintf("%v", exported)
				}
			default:
				result = fmt.Sprintf("%v", exported)
			}
		} else {
			result = "undefined"
		}

		return e.vm.ToValue(map[string]interface{}{
			"result": result,
			"error":  "",
			"time":   elapsed,
		})
	})

	// ── Bind execShell — eksekusi perintah shell dari Go ──
	// Digunakan oleh plugin exec/sh (owner only)
	// Go menjalankan command via os/exec dengan timeout 60 detik
	// Mengembalikan { stdout: string, stderr: string, error: string, time: number }
	e.vm.Set("execShell", func(call goja.FunctionCall) goja.Value {
		command := call.Argument(0).String()
		start := time.Now()

		// Timeout 60 detik untuk mencegah proses hang
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		cmd := exec.CommandContext(ctx, "bash", "-c", command)
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		err := cmd.Run()
		elapsed := time.Since(start).Milliseconds()

		errStr := ""
		if err != nil {
			errStr = err.Error()
		}

		// Truncate output jika terlalu panjang (max 40k chars)
		outStr := stdout.String()
		errOut := stderr.String()
		if len(outStr) > 40000 {
			outStr = outStr[:40000] + "\n\n... (Output terpotong)"
		}
		if len(errOut) > 40000 {
			errOut = errOut[:40000] + "\n\n... (Output terpotong)"
		}

		return e.vm.ToValue(map[string]interface{}{
			"stdout": outStr,
			"stderr": errOut,
			"error":  errStr,
			"time":   elapsed,
		})
	})

	// ── Bind konfigurasi ──
	e.vm.Set("BOT_CONFIG", map[string]interface{}{
		"name":         e.cfg.BotName,
		"prefix":       e.cfg.Prefix,
		"ownerNumbers": e.cfg.OwnerNumbers,
		"ownerName":    e.cfg.OwnerName,
		"instanceId":   e.cfg.InstanceID,
	})

	// ── Bind conn object (fungsi WhatsApp) ──
	e.bindConnObject()

	// ── Bind db object (MongoDB) ──
	e.bindDBObject()

	// ── Bind metadata encode/decode (Base64 + ROT13 + Base64, sama persis dengan Leena) ──
	e.vm.Set("metadataEncode", func(call goja.FunctionCall) goja.Value {
		text := call.Argument(0).String()
		// Step 1: UTF-8 → Base64
		b64 := base64.StdEncoding.EncodeToString([]byte(text))
		// Step 2: ROT13
		rot := rot13(b64)
		// Step 3: ROT13 result → Base64 lagi
		result := base64.StdEncoding.EncodeToString([]byte(rot))
		return e.vm.ToValue(result)
	})

	e.vm.Set("metadataDecode", func(call goja.FunctionCall) goja.Value {
		text := call.Argument(0).String()
		// Step 1: Base64 decode
		decoded, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return e.vm.ToValue("")
		}
		// Step 2: ROT13
		rot := rot13(string(decoded))
		// Step 3: Base64 decode lagi → UTF-8
		result, err := base64.StdEncoding.DecodeString(rot)
		if err != nil {
			return e.vm.ToValue("")
		}
		return e.vm.ToValue(string(result))
	})

	// ── Setup setTimeout polyfill ──
	e.vm.Set("setTimeout", func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			return goja.Undefined()
		}
		delay := call.Argument(1).ToInteger()
		go func() {
			time.Sleep(time.Duration(delay) * time.Millisecond)
			e.mu.Lock()
			defer e.mu.Unlock()
			_, err := fn(goja.Undefined())
			if err != nil {
				logError("GOJA", "setTimeout execution error: %v", err)
			}
		}()
		return goja.Undefined()
	})

	// ── Setup CommonJS require() ──
	e.setupRequire()

	// ── Load handler.js ──
	handlerPath := filepath.Join(e.jsDir, "handler.js")
	handlerCode, err := os.ReadFile(handlerPath)
	if err != nil {
		return fmt.Errorf("gagal membaca handler.js: %w", err)
	}

	// Wrap dalam IIFE agar module.exports bekerja
	wrapped := fmt.Sprintf(`(function() { var module = {exports:{}}; var exports = module.exports; %s; return module.exports; })()`, string(handlerCode))

	handlerModule, err := e.vm.RunString(wrapped)
	if err != nil {
		return fmt.Errorf("gagal eksekusi handler.js: %w", err)
	}

	// Ambil fungsi handleMessage dari handler.js
	handlerObj := handlerModule.ToObject(e.vm)
	handleFn, ok := goja.AssertFunction(handlerObj.Get("handleMessage"))
	if !ok {
		return fmt.Errorf("handler.js harus export fungsi handleMessage")
	}
	e.handleMessageFn = handleFn

	return nil
}

// HandleMessage dipanggil dari Go event handler.
// Mengkonversi whatsmeow event → JS object, lalu memanggil handler.js
func (e *GojaEngine) HandleMessage(evt *events.Message) error {
	// Serialize whatsmeow event ke format yang bisa dipahami JS
	msgObj := e.serializeMessage(evt)

	// Pastikan Goja VM hanya diakses oleh 1 goroutine pada satu waktu
	e.mu.Lock()
	defer e.mu.Unlock()

	// Panggil handleMessage(rawMsg) di JS
	_, err := e.handleMessageFn(goja.Undefined(), e.vm.ToValue(msgObj))
	if err != nil {
		if jsErr, ok := err.(*goja.Exception); ok {
			return fmt.Errorf("JS error: %s", jsErr.String())
		}
		return err
	}
	return nil
}

// ═══════════════════════════════════════════════════════════════════
//  SERIALIZE — Konversi whatsmeow event → JS plain object
//  Mengikuti pattern serialize Leena: flatten semua field penting
// ═══════════════════════════════════════════════════════════════════

func (e *GojaEngine) serializeMessage(evt *events.Message) map[string]interface{} {
	info := evt.Info
	msg := evt.Message

	// Unwrap message containers (viewOnce, ephemeral, deviceSent, edited)
	isEdited := false
	if msg.GetDeviceSentMessage() != nil && msg.GetDeviceSentMessage().GetMessage() != nil {
		msg = msg.GetDeviceSentMessage().GetMessage()
	}
	if msg.GetEphemeralMessage() != nil && msg.GetEphemeralMessage().GetMessage() != nil {
		msg = msg.GetEphemeralMessage().GetMessage()
	}
	if msg.GetViewOnceMessage() != nil && msg.GetViewOnceMessage().GetMessage() != nil {
		msg = msg.GetViewOnceMessage().GetMessage()
	}
	if msg.GetViewOnceMessageV2() != nil && msg.GetViewOnceMessageV2().GetMessage() != nil {
		msg = msg.GetViewOnceMessageV2().GetMessage()
	}
	if msg.GetDocumentWithCaptionMessage() != nil && msg.GetDocumentWithCaptionMessage().GetMessage() != nil {
		msg = msg.GetDocumentWithCaptionMessage().GetMessage()
	}
	if msg.GetEditedMessage() != nil && msg.GetEditedMessage().GetMessage() != nil {
		isEdited = true
		msg = msg.GetEditedMessage().GetMessage()
	}

	// ── Extract body dan message type ──
	body := ""
	messageType := "unknown"
	var media map[string]interface{}

	switch {
	case msg.GetConversation() != "":
		body = msg.GetConversation()
		messageType = "conversation"
	case msg.GetExtendedTextMessage() != nil:
		body = msg.GetExtendedTextMessage().GetText()
		messageType = "extendedText"
	case msg.GetImageMessage() != nil:
		body = msg.GetImageMessage().GetCaption()
		messageType = "image"
		media = map[string]interface{}{
			"mimetype": msg.GetImageMessage().GetMimetype(),
		}
	case msg.GetVideoMessage() != nil:
		body = msg.GetVideoMessage().GetCaption()
		messageType = "video"
		media = map[string]interface{}{
			"mimetype": msg.GetVideoMessage().GetMimetype(),
		}
	case msg.GetAudioMessage() != nil:
		messageType = "audio"
		media = map[string]interface{}{
			"mimetype": msg.GetAudioMessage().GetMimetype(),
			"ptt":      msg.GetAudioMessage().GetPTT(),
		}
	case msg.GetDocumentMessage() != nil:
		body = msg.GetDocumentMessage().GetTitle()
		messageType = "document"
		media = map[string]interface{}{
			"mimetype": msg.GetDocumentMessage().GetMimetype(),
			"fileName": msg.GetDocumentMessage().GetFileName(),
		}
	case msg.GetStickerMessage() != nil:
		messageType = "sticker"
		media = map[string]interface{}{
			"mimetype": msg.GetStickerMessage().GetMimetype(),
		}
	case msg.GetContactMessage() != nil:
		body = msg.GetContactMessage().GetDisplayName()
		messageType = "contact"
	}

	// ── Sender resolution ──
	// WhatsApp modern menggunakan LID (Linked ID) sebagai Sender
	// LID format: "227204004900968@lid" — ini BUKAN nomor telepon!
	// Nomor telepon asli ada di SenderAlt: "6288294961496@s.whatsapp.net"
	// Ini sama persis dengan cara Leena handle SenderAlt vs Sender
	sender := info.Sender.String()
	senderNumber := info.Sender.User
	from := info.Chat.String()
	senderLid := ""

	// Ekstrak senderLid
	if info.Sender.Server == "lid" {
		senderLid = info.Sender.ToNonAD().String()
	} else if info.SenderAlt.Server == "lid" {
		senderLid = info.SenderAlt.ToNonAD().String()
	}

	// Jika SenderAlt tersedia dan merupakan nomor telepon (@s.whatsapp.net),
	// gunakan itu sebagai sender dan senderNumber
	if !info.SenderAlt.IsEmpty() && info.SenderAlt.Server == "s.whatsapp.net" {
		sender = info.SenderAlt.ToNonAD().String()
		senderNumber = info.SenderAlt.User
	} else if info.Sender.Server == "s.whatsapp.net" {
		// Sender sudah berupa nomor telepon, strip device suffix
		sender = info.Sender.ToNonAD().String()
		senderNumber = info.Sender.User
	}

	// Untuk private chat dengan LID, gunakan SenderAlt sebagai `from` juga
	if !info.IsGroup && info.Chat.Server == "lid" && !info.SenderAlt.IsEmpty() {
		from = info.SenderAlt.ToNonAD().String()
	}

	// ── Quoted message ──
	var quoted map[string]interface{}
	contextInfo := getContextInfo(msg)
	if contextInfo != nil && contextInfo.GetQuotedMessage() != nil {
		qm := contextInfo.GetQuotedMessage()
		qBody := ""
		if qm.GetConversation() != "" {
			qBody = qm.GetConversation()
		} else if qm.GetExtendedTextMessage() != nil {
			qBody = qm.GetExtendedTextMessage().GetText()
		} else if qm.GetImageMessage() != nil {
			qBody = qm.GetImageMessage().GetCaption()
		}
		quoted = map[string]interface{}{
			"id":     contextInfo.GetStanzaID(),
			"sender": contextInfo.GetParticipant(),
			"body":   qBody,
		}
	}

	// ── Build serialized object ──
	result := map[string]interface{}{
		"id":          info.ID,
		"from":        from,
		"sender":      sender,
		"senderNumber": senderNumber,
		"senderLid":   senderLid,
		"pushName":    info.PushName,
		"isGroup":     info.IsGroup,
		"isFromMe":    info.IsFromMe,
		"timestamp":   info.Timestamp.UnixMilli(),
		"body":        body,
		"messageType": messageType,
		"media":       media,
		"quoted":      quoted,
		"isEdited":    isEdited,
		// Raw protobuf message disimpan sebagai reference untuk downloadMedia
		"_rawMsg":     evt,
	}

	// ── Mentioned JIDs ──
	if contextInfo != nil {
		var mentions []string
		for _, jid := range contextInfo.GetMentionedJID() {
			mentions = append(mentions, jid)
		}
		result["mentionedJids"] = mentions
	}

	return result
}

// getContextInfo mengambil ContextInfo dari berbagai tipe pesan
func getContextInfo(msg *waProto.Message) *waProto.ContextInfo {
	if msg.GetExtendedTextMessage() != nil {
		return msg.GetExtendedTextMessage().GetContextInfo()
	}
	if msg.GetImageMessage() != nil {
		return msg.GetImageMessage().GetContextInfo()
	}
	if msg.GetVideoMessage() != nil {
		return msg.GetVideoMessage().GetContextInfo()
	}
	if msg.GetDocumentMessage() != nil {
		return msg.GetDocumentMessage().GetContextInfo()
	}
	return nil
}

// ═══════════════════════════════════════════════════════════════════
//  BIND CONN OBJECT — Fungsi WhatsApp yang bisa dipanggil dari JS
// ═══════════════════════════════════════════════════════════════════

func generateGojaMessageID() types.MessageID {
	b := make([]byte, 9)
	rand.Read(b)
	return types.MessageID("GOJA" + strings.ToUpper(hex.EncodeToString(b)))
}

func (e *GojaEngine) bindConnObject() {
	conn := e.vm.NewObject()

	// conn.sendMessage(jid, text) → returns message ID string (untuk sendEdit)
	conn.Set("sendMessage", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		text := call.Argument(1).String()

		recipient, _ := types.ParseJID(jid)
		msgID := generateGojaMessageID()
		resp, err := e.client.SendMessage(context.Background(), recipient, &waProto.Message{
			Conversation: proto.String(text),
		}, whatsmeow.SendRequestExtra{ID: msgID})
		if err != nil {
			logError("SEND", "sendMessage gagal: %v", err)
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(resp.ID)
	})

	// conn.reply(jid, text, quotedID)
	conn.Set("reply", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		text := call.Argument(1).String()
		quotedID := call.Argument(2).String()

		recipient, _ := types.ParseJID(jid)
		msgID := generateGojaMessageID()
		_, err := e.client.SendMessage(context.Background(), recipient, &waProto.Message{
			ExtendedTextMessage: &waProto.ExtendedTextMessage{
				Text: proto.String(text),
				ContextInfo: &waProto.ContextInfo{
					StanzaID:    proto.String(quotedID),
					Participant: proto.String(jid),
				},
			},
		}, whatsmeow.SendRequestExtra{ID: msgID})
		if err != nil {
			logError("SEND", "reply gagal: %v", err)
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(msgID)
	})

	// conn.sendImage(jid, media, caption)
	conn.Set("sendImage", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		imgData, err := e.resolveMediaToBytes(call.Argument(1))
		if err != nil || len(imgData) == 0 {
			logError("SEND", "sendImage: gagal resolve media: %v", err)
			return e.vm.ToValue(false)
		}
		caption := ""

		recipient, _ := types.ParseJID(jid)
		uploaded, err := e.client.Upload(context.Background(), imgData, whatsmeow.MediaImage)
		if err != nil {
			logError("SEND", "upload image gagal: %v", err)
			return e.vm.ToValue(false)
		}
		msgID := generateGojaMessageID()
		_, err = e.client.SendMessage(context.Background(), recipient, &waProto.Message{
			ImageMessage: &waProto.ImageMessage{
				Caption:       proto.String(caption),
				Mimetype:      proto.String("image/jpeg"),
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    proto.Uint64(uint64(len(imgData))),
			},
		}, whatsmeow.SendRequestExtra{ID: msgID})
		if err != nil {
			logError("SEND", "sendImage gagal: %v", err)
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(msgID)
	})

	// conn.sendSticker(jid, media)
	conn.Set("sendSticker", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		imgData, err := e.resolveMediaToBytes(call.Argument(1))
		if err != nil || len(imgData) == 0 {
			logError("SEND", "sendSticker: gagal resolve media: %v", err)
			return e.vm.ToValue(false)
		}

		webpData, err := convertToWebP(imgData)
		if err != nil {
			logError("SEND", "convert to WebP gagal: %v", err)
			return e.vm.ToValue(false)
		}

		recipient, _ := types.ParseJID(jid)
		uploaded, err := e.client.Upload(context.Background(), webpData, whatsmeow.MediaImage)
		if err != nil {
			logError("SEND", "upload sticker gagal: %v", err)
			return e.vm.ToValue(false)
		}
		_, err = e.client.SendMessage(context.Background(), recipient, &waProto.Message{
			StickerMessage: &waProto.StickerMessage{
				Mimetype:      proto.String("image/webp"),
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    proto.Uint64(uint64(len(webpData))),
			},
		})
		if err != nil {
			logError("SEND", "sendSticker gagal: %v", err)
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(true)
	})

	// conn.sendContact(jid, name, phone)
	conn.Set("sendContact", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		name := call.Argument(1).String()
		phone := call.Argument(2).String()

		vcard := fmt.Sprintf("BEGIN:VCARD\nVERSION:3.0\nN:;%s;;;\nFN:%s\nTEL;type=CELL;waid=%s:+%s\nEND:VCARD", name, name, phone, phone)

		recipient, _ := types.ParseJID(jid)
		msgID := generateGojaMessageID()
		_, err := e.client.SendMessage(context.Background(), recipient, &waProto.Message{
			ContactMessage: &waProto.ContactMessage{
				DisplayName: proto.String(name),
				Vcard:       proto.String(vcard),
			},
		}, whatsmeow.SendRequestExtra{ID: msgID})
		if err != nil {
			logError("SEND", "sendContact gagal: %v", err)
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(msgID)
	})

	// conn.sendVideo(jid, media, caption)
	conn.Set("sendVideo", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		mediaData, err := e.resolveMediaToBytes(call.Argument(1))
		if err != nil {
			logError("SEND", "sendVideo resolve media gagal: %v", err)
			return e.vm.ToValue(false)
		}
		caption := ""
		if len(call.Arguments) > 2 {
			caption = call.Argument(2).String()
		}

		recipient, _ := types.ParseJID(jid)
		uploaded, err := e.client.Upload(context.Background(), mediaData, whatsmeow.MediaVideo)
		if err != nil {
			logError("SEND", "upload video gagal: %v", err)
			return e.vm.ToValue(false)
		}
		msgID := generateGojaMessageID()
		_, err = e.client.SendMessage(context.Background(), recipient, &waProto.Message{
			VideoMessage: &waProto.VideoMessage{
				Caption:       proto.String(caption),
				Mimetype:      proto.String("video/mp4"),
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    proto.Uint64(uint64(len(mediaData))),
			},
		}, whatsmeow.SendRequestExtra{ID: msgID})
		if err != nil {
			logError("SEND", "sendVideo gagal: %v", err)
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(msgID)
	})

	// conn.sendAudio(jid, media, isPTT)
	conn.Set("sendAudio", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		mediaData, err := e.resolveMediaToBytes(call.Argument(1))
		if err != nil {
			logError("SEND", "sendAudio resolve media gagal: %v", err)
			return e.vm.ToValue(false)
		}
		ptt := false
		if len(call.Arguments) > 2 {
			ptt = call.Argument(2).ToBoolean()
		}

		mimetype := "audio/mp4"
		if ptt {
			mimetype = "audio/ogg; codecs=opus"
		}

		recipient, _ := types.ParseJID(jid)
		uploaded, err := e.client.Upload(context.Background(), mediaData, whatsmeow.MediaAudio)
		if err != nil {
			logError("SEND", "upload audio gagal: %v", err)
			return e.vm.ToValue(false)
		}
		msgID := generateGojaMessageID()
		_, err = e.client.SendMessage(context.Background(), recipient, &waProto.Message{
			AudioMessage: &waProto.AudioMessage{
				PTT:           proto.Bool(ptt),
				Mimetype:      proto.String(mimetype),
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    proto.Uint64(uint64(len(mediaData))),
			},
		}, whatsmeow.SendRequestExtra{ID: msgID})
		if err != nil {
			logError("SEND", "sendAudio gagal: %v", err)
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(msgID)
	})

	// conn.sendDocument(jid, media, fileName, mimetype)
	conn.Set("sendDocument", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		mediaData, err := e.resolveMediaToBytes(call.Argument(1))
		if err != nil {
			logError("SEND", "sendDocument resolve media gagal: %v", err)
			return e.vm.ToValue(false)
		}
		fileName := "document.bin"
		if len(call.Arguments) > 2 {
			fileName = call.Argument(2).String()
		}
		mimetype := "application/octet-stream"
		if len(call.Arguments) > 3 {
			mimetype = call.Argument(3).String()
		}

		recipient, _ := types.ParseJID(jid)
		uploaded, err := e.client.Upload(context.Background(), mediaData, whatsmeow.MediaDocument)
		if err != nil {
			logError("SEND", "upload document gagal: %v", err)
			return e.vm.ToValue(false)
		}
		msgID := generateGojaMessageID()
		_, err = e.client.SendMessage(context.Background(), recipient, &waProto.Message{
			DocumentMessage: &waProto.DocumentMessage{
				FileName:      proto.String(fileName),
				Mimetype:      proto.String(mimetype),
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    proto.Uint64(uint64(len(mediaData))),
			},
		}, whatsmeow.SendRequestExtra{ID: msgID})
		if err != nil {
			logError("SEND", "sendDocument gagal: %v", err)
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(msgID)
	})

	// conn.sendEdit(jid, msgID, newText)
	// Edit pesan yang sudah dikirim sebelumnya
	conn.Set("sendEdit", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		msgID := call.Argument(1).String()
		newText := call.Argument(2).String()

		recipient, _ := types.ParseJID(jid)
		_, err := e.client.SendMessage(context.Background(), recipient, &waProto.Message{
			EditedMessage: &waProto.FutureProofMessage{
				Message: &waProto.Message{
					ProtocolMessage: &waProto.ProtocolMessage{
						Key: &waCommon.MessageKey{
							FromMe:    proto.Bool(true),
							RemoteJID: proto.String(jid),
							ID:        proto.String(msgID),
						},
						Type:          waProto.ProtocolMessage_MESSAGE_EDIT.Enum(),
						EditedMessage: &waProto.Message{
							Conversation: proto.String(newText),
						},
						TimestampMS: proto.Int64(time.Now().UnixMilli()),
					},
				},
			},
		})
		if err != nil {
			logError("SEND", "sendEdit gagal: %v", err)
			return e.vm.ToValue(false)
		}
		return e.vm.ToValue(true)
	})

	// conn.downloadMedia(rawMsg) → ArrayBuffer
	// Download media dari pesan WhatsApp (image/video/audio/document/sticker)
	conn.Set("downloadMedia", func(call goja.FunctionCall) goja.Value {
		rawObj := call.Argument(0).ToObject(e.vm)
		rawMsgVal := rawObj.Get("_rawMsg")
		if rawMsgVal == nil {
			logError("DL", "downloadMedia: _rawMsg is nil")
			return goja.Null()
		}

		evt, ok := rawMsgVal.Export().(*events.Message)
		if !ok {
			logError("DL", "downloadMedia: invalid _rawMsg type")
			return goja.Null()
		}

		msg := evt.Message
		// Unwrap containers
		if msg.GetDeviceSentMessage() != nil {
			msg = msg.GetDeviceSentMessage().GetMessage()
		}
		if msg.GetEphemeralMessage() != nil {
			msg = msg.GetEphemeralMessage().GetMessage()
		}
		if msg.GetViewOnceMessage() != nil {
			msg = msg.GetViewOnceMessage().GetMessage()
		}
		if msg.GetViewOnceMessageV2() != nil {
			msg = msg.GetViewOnceMessageV2().GetMessage()
		}

		var downloadable whatsmeow.DownloadableMessage
		switch {
		case msg.GetImageMessage() != nil:
			downloadable = msg.GetImageMessage()
		case msg.GetVideoMessage() != nil:
			downloadable = msg.GetVideoMessage()
		case msg.GetAudioMessage() != nil:
			downloadable = msg.GetAudioMessage()
		case msg.GetDocumentMessage() != nil:
			downloadable = msg.GetDocumentMessage()
		case msg.GetStickerMessage() != nil:
			downloadable = msg.GetStickerMessage()
		default:
			logError("DL", "downloadMedia: no downloadable media found")
			return goja.Null()
		}

		data, err := e.client.Download(context.Background(), downloadable)
		if err != nil {
			logError("DL", "downloadMedia gagal: %v", err)
			return goja.Null()
		}

		// Return sebagai ArrayBuffer agar JS bisa mengaksesnya
		ab := e.vm.NewArrayBuffer(data)
		return e.vm.ToValue(ab)
	})

	e.vm.Set("conn", conn)
}

// ═══════════════════════════════════════════════════════════════════
//  BIND JADIBOT MANAGER — JadiBot operations callable dari JS
// ═══════════════════════════════════════════════════════════════════

func (e *GojaEngine) BindJadiBotManager(jm *JadiBotManager) {
	jbm := e.vm.NewObject()

	// jadibotMgr.addBot(phone, ownerJid) → { success, message, pairCode, keyId }
	jbm.Set("addBot", func(call goja.FunctionCall) goja.Value {
		phone := call.Argument(0).String()
		ownerJid := call.Argument(1).String()

		code, keyID, err := jm.AddBot(phone, ownerJid)
		if err != nil {
			return e.vm.ToValue(map[string]interface{}{
				"success":  false,
				"message":  err.Error(),
				"pairCode": "",
				"keyId":    "",
			})
		}
		return e.vm.ToValue(map[string]interface{}{
			"success":  true,
			"message":  fmt.Sprintf("Sub-bot %s berhasil didaftarkan!", phone),
			"pairCode": code,
			"keyId":    keyID,
		})
	})

	// jadibotMgr.stopBot(phone, callerJid) → { success, message }
	jbm.Set("stopBot", func(call goja.FunctionCall) goja.Value {
		phone := call.Argument(0).String()
		err := jm.StopBot(phone)
		if err != nil {
			return e.vm.ToValue(map[string]interface{}{
				"success": false,
				"message": err.Error(),
			})
		}
		return e.vm.ToValue(map[string]interface{}{
			"success": true,
			"message": fmt.Sprintf("Bot %s berhasil dihentikan.", phone),
		})
	})

	// jadibotMgr.listBots() → array of bot info
	jbm.Set("listBots", func(call goja.FunctionCall) goja.Value {
		list := jm.ListBots()
		if list == nil {
			list = []map[string]interface{}{}
		}
		return e.vm.ToValue(list)
	})

	// jadibotMgr.getByOwner(ownerJid) → bot info or null
	jbm.Set("getByOwner", func(call goja.FunctionCall) goja.Value {
		ownerJid := call.Argument(0).String()
		var result map[string]interface{}
		jm.bots.Range(func(key, value interface{}) bool {
			bot := value.(*JadiBot)
			if bot.OwnerJID == ownerJid {
				result = map[string]interface{}{
					"phone":     bot.Phone,
					"owner":     bot.OwnerJID,
					"keyId":     bot.KeyID,
					"status":    bot.Status,
					"createdAt": bot.CreatedAt.UnixMilli(),
				}
				return false
			}
			return true
		})
		if result == nil {
			return goja.Null()
		}
		return e.vm.ToValue(result)
	})

	// jadibotMgr.totalBots() → number
	jbm.Set("totalBots", func(call goja.FunctionCall) goja.Value {
		count := 0
		jm.bots.Range(func(_, _ interface{}) bool {
			count++
			return true
		})
		return e.vm.ToValue(count)
	})

	e.vm.Set("jadibotMgr", jbm)
}

// ═══════════════════════════════════════════════════════════════════
//  BIND DB OBJECT — MongoDB operations callable dari JS
// ═══════════════════════════════════════════════════════════════════

func (e *GojaEngine) bindDBObject() {
	db := e.vm.NewObject()

	db.Set("getGroup", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		result, err := e.mongoDB.GetGroup(jid)
		if err != nil || result == nil {
			return goja.Null()
		}
		return e.vm.ToValue(bsonToMap(result))
	})

	db.Set("upsertGroup", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		dataVal := call.Argument(1).Export()
		data, ok := dataVal.(map[string]interface{})
		if !ok {
			return e.vm.ToValue(false)
		}
		err := e.mongoDB.UpsertGroup(jid, mapToBson(data))
		return e.vm.ToValue(err == nil)
	})

	db.Set("getUser", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		result, err := e.mongoDB.GetUser(jid)
		if err != nil || result == nil {
			return goja.Null()
		}
		return e.vm.ToValue(bsonToMap(result))
	})

	db.Set("upsertUser", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		dataVal := call.Argument(1).Export()
		data, ok := dataVal.(map[string]interface{})
		if !ok {
			return e.vm.ToValue(false)
		}
		err := e.mongoDB.UpsertUser(jid, mapToBson(data))
		return e.vm.ToValue(err == nil)
	})

	db.Set("isUserBanned", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		return e.vm.ToValue(e.mongoDB.IsUserBanned(jid))
	})

	db.Set("isUserRegistered", func(call goja.FunctionCall) goja.Value {
		jid := call.Argument(0).String()
		return e.vm.ToValue(e.mongoDB.IsUserRegistered(jid))
	})

	db.Set("ping", func(call goja.FunctionCall) goja.Value {
		duration := e.mongoDB.PingLocal()
		if duration < 0 {
			return e.vm.ToValue(-1)
		}
		return e.vm.ToValue(duration.Milliseconds())
	})

	e.vm.Set("db", db)

	// Inject process object
	processObj := e.vm.NewObject()
	processObj.Set("uptime", func() float64 {
		return time.Since(startTime).Seconds()
	})
	processObj.Set("memoryUsage", func() map[string]interface{} {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return map[string]interface{}{
			"rss":      m.Sys,
			"heapUsed": m.HeapAlloc,
		}
	})
	processObj.Set("version", "go"+runtime.Version())
	e.vm.Set("process", processObj)
}

// ═══════════════════════════════════════════════════════════════════
//  COMMONJS REQUIRE() — Emulasi sistem module CommonJS untuk Goja
// ═══════════════════════════════════════════════════════════════════

func (e *GojaEngine) setupRequire() {
	moduleCache := make(map[string]goja.Value)

	e.vm.Set("clearRequireCache", func() {
		moduleCache = make(map[string]goja.Value)
	})

	e.vm.Set("require", func(call goja.FunctionCall) goja.Value {
		modulePath := call.Argument(0).String()

		// Resolve path relatif ke js directory
		absPath := modulePath
		if !filepath.IsAbs(modulePath) {
			absPath = filepath.Join(e.jsDir, modulePath)
		}
		if !strings.HasSuffix(absPath, ".js") {
			absPath += ".js"
		}

		// Check cache
		if cached, ok := moduleCache[absPath]; ok {
			return cached
		}

		code, err := os.ReadFile(absPath)
		if err != nil {
			panic(e.vm.NewGoError(fmt.Errorf("require: cannot find module '%s': %w", modulePath, err)))
		}

		// Wrap dalam function scope dengan module dan exports
		wrapped := fmt.Sprintf(
			`(function(module, exports, __filename, __dirname) { %s ; return module.exports; })`,
			string(code),
		)

		fn, err := e.vm.RunString(wrapped)
		if err != nil {
			panic(e.vm.NewGoError(fmt.Errorf("require: error compiling '%s': %w", modulePath, err)))
		}

		callable, ok := goja.AssertFunction(fn)
		if !ok {
			panic(e.vm.NewGoError(fmt.Errorf("require: '%s' is not a function", modulePath)))
		}

		moduleObj := e.vm.NewObject()
		exportsObj := e.vm.NewObject()
		moduleObj.Set("exports", exportsObj)

		result, err := callable(
			goja.Undefined(),
			moduleObj,
			exportsObj,
			e.vm.ToValue(absPath),
			e.vm.ToValue(filepath.Dir(absPath)),
		)
		if err != nil {
			panic(e.vm.NewGoError(fmt.Errorf("require: error executing '%s': %w", modulePath, err)))
		}

		moduleCache[absPath] = result
		return result
	})
}

// ═══════════════════════════════════════════════════════════════════
//  UTILITY FUNCTIONS — Helper yang di-bind ke JS
// ═══════════════════════════════════════════════════════════════════

func (e *GojaEngine) jsLog(call goja.FunctionCall) goja.Value {
	level := call.Argument(0).String()
	msg := call.Argument(1).String()
	switch strings.ToLower(level) {
	case "error":
		logError("JS", "%s", msg)
	case "warn":
		logWarn("JS", "%s", msg)
	default:
		logInfo("JS", "%s", msg)
	}
	return goja.Undefined()
}

func (e *GojaEngine) jsReadDir(call goja.FunctionCall) goja.Value {
	dirPath := call.Argument(0).String()
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return e.vm.ToValue([]interface{}{})
	}
	var result []map[string]interface{}
	for _, entry := range entries {
		result = append(result, map[string]interface{}{
			"name":  entry.Name(),
			"isDir": entry.IsDir(),
		})
	}
	return e.vm.ToValue(result)
}

func (e *GojaEngine) jsReadFile(call goja.FunctionCall) goja.Value {
	filePath := call.Argument(0).String()
	data, err := os.ReadFile(filePath)
	if err != nil {
		return goja.Null()
	}
	return e.vm.ToValue(string(data))
}

// jsToBytes mengkonversi JS ArrayBuffer/Uint8Array/Array ke Go []byte
// Ini adalah bagian krusial dari memory bridging Go ↔ JS
func (e *GojaEngine) jsToBytes(val goja.Value) []byte {
	if val == nil || goja.IsNull(val) || goja.IsUndefined(val) {
		return nil
	}

	exported := val.Export()

	switch v := exported.(type) {
	case goja.ArrayBuffer:
		return v.Bytes()
	case []byte:
		return v
	case []interface{}:
		bytes := make([]byte, len(v))
		for i, b := range v {
			if n, ok := b.(int64); ok {
				bytes[i] = byte(n)
			}
		}
		return bytes
	}
	return nil
}

// resolveMediaToBytes mengambil goja.Value (URL string, path string, atau ArrayBuffer) dan mengembalikannya sebagai []byte
func (e *GojaEngine) resolveMediaToBytes(val goja.Value) ([]byte, error) {
	if val == nil || goja.IsNull(val) || goja.IsUndefined(val) {
		return nil, fmt.Errorf("media is null or undefined")
	}

	exported := val.Export()
	switch v := exported.(type) {
	case string:
		if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
			// Download dari URL
			resp, err := http.Get(v)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			return io.ReadAll(resp.Body)
		}
		// Asumsi lokal file path
		return os.ReadFile(v)
	case goja.ArrayBuffer:
		return v.Bytes(), nil
	case []byte:
		return v, nil
	case []interface{}:
		bytes := make([]byte, len(v))
		for i, b := range v {
			if n, ok := b.(int64); ok {
				bytes[i] = byte(n)
			}
		}
		return bytes, nil
	default:
		return nil, fmt.Errorf("unsupported media type: %T", exported)
	}
}

// convertToWebP mengkonversi image bytes ke format WebP menggunakan ImageMagick.
// Sticker WhatsApp membutuhkan format WebP dengan ukuran max 512x512.
func convertToWebP(input []byte) ([]byte, error) {
	cmd := exec.Command("convert", "-", "-resize", "512x512", "-gravity", "center", "-extent", "512x512", "webp:-")
	cmd.Stdin = strings.NewReader(string(input))
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ImageMagick convert gagal: %w", err)
	}
	return out, nil
}

// ─── BSON helpers ──────────────────────────────────────────────────

func bsonToMap(b bson.M) map[string]interface{} {
	result := make(map[string]interface{})
	for k, v := range b {
		result[k] = v
	}
	return result
}

func mapToBson(m map[string]interface{}) bson.M {
	result := bson.M{}
	for k, v := range m {
		result[k] = v
	}
	return result
}

// ═══════════════════════════════════════════════════════════════════
//  HOT RELOAD SYSTEM
// ═══════════════════════════════════════════════════════════════════

func (e *GojaEngine) AutoReloadPlugins() {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		logError("WATCH", "Gagal start fsnotify: %v", err)
		return
	}

	pluginsDir := filepath.Join(e.jsDir, "plugins")

	// Scan folder secara rekursif dan tambahkan ke watcher
	err = filepath.Walk(pluginsDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.IsDir() {
			watcher.Add(path)
		}
		return nil
	})
	if err != nil {
		logError("WATCH", "Gagal membaca direktori plugin: %v", err)
	}

	go func() {
		defer watcher.Close()
		var timer *time.Timer
		for {
			select {
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) || event.Has(fsnotify.Remove) {
					// Jika ada direktori baru, tambahkan ke watcher
					if event.Has(fsnotify.Create) {
						if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
							watcher.Add(event.Name)
						}
					}

					// Debounce: tunggu file benar-benar selesai ditulis
					if timer != nil {
						timer.Stop()
					}
					timer = time.AfterFunc(500*time.Millisecond, func() {
						logInfo("RELOAD", "Perubahan terdeteksi: %s", filepath.Base(event.Name))
						e.mu.Lock()
						defer e.mu.Unlock()

						_, err := e.vm.RunString(`
							if (typeof reloadPlugins === 'function') {
								reloadPlugins();
							}
						`)
						if err != nil {
							logError("RELOAD", "Gagal auto-reload: %v", err)
						} else {
							logInfo("RELOAD", "✅ Auto-reload berhasil!")
						}
					})
				}
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				logError("WATCH", "Watcher error: %v", err)
			}
		}
	}()
}

// rot13 menerapkan cipher ROT13 pada huruf alfabet saja (a-z, A-Z)
// Sama persis dengan Leena metadata.js: c.charCodeAt(0) + (c.toLowerCase() < 'n' ? 13 : -13)
func rot13(s string) string {
	result := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z':
			result[i] = 'a' + (c-'a'+13)%26
		case c >= 'A' && c <= 'Z':
			result[i] = 'A' + (c-'A'+13)%26
		default:
			result[i] = c
		}
	}
	return string(result)
}
