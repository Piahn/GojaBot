'use strict';

// ═══════════════════════════════════════════════════════════════════
//  Plugin: sticker — Convert image/video → stiker WhatsApp
//
//  CARA KERJA BRIDGING MEMORY GO ↔ JS:
//  1. Plugin memanggil conn.downloadMedia(msg._rawMsg)
//  2. Go menerima reference ke events.Message (stored di _rawMsg)
//  3. Go download media bytes dari WhatsApp server
//  4. Go return ArrayBuffer ke JS (shared memory, zero-copy)
//  5. Plugin memanggil conn.sendSticker(jid, arrayBuffer)
//  6. Go menerima ArrayBuffer, konversi ke []byte
//  7. Go konversi ke WebP menggunakan ImageMagick (exec)
//  8. Go upload WebP ke WhatsApp dan kirim sebagai sticker
//
//  Seluruh proses terjadi di dalam 1 proses Go. Tidak ada HTTP.
// ═══════════════════════════════════════════════════════════════════

module.exports = {
  name: 'sticker',
  command: ['sticker', 's', 'stiker'],
  category: 'tools',
  description: 'Convert gambar/video menjadi stiker',

  handler: function(msg, { conn }) {
    // Cek apakah pesan mengandung media (image/video)
    const isImage = msg.messageType === 'image';
    const isVideo = msg.messageType === 'video';

    // Juga support: reply ke gambar/video dengan command .sticker
    const hasQuotedMedia = msg.quoted &&
      (msg.quoted.body !== '' || msg.messageType === 'extendedText');

    if (!isImage && !isVideo && !hasQuotedMedia) {
      conn.sendMessage(msg.from,
        '📎 Kirim gambar/video dengan caption *' + msg.prefix + 'sticker*\n' +
        'atau reply gambar/video dengan *' + msg.prefix + 'sticker*'
      );
      return;
    }

    // Download media dari WhatsApp via Go bridge
    // conn.downloadMedia() memanggil whatsmeow.Client.Download()
    // dan mengembalikan ArrayBuffer langsung ke JS
    const mediaData = conn.downloadMedia(msg._rawMsg);

    if (!mediaData) {
      conn.sendMessage(msg.from, '❌ Gagal mengunduh media. Coba lagi.');
      return;
    }

    // Kirim sebagai sticker
    // conn.sendSticker() memanggil Go yang:
    // 1. Menerima ArrayBuffer dari JS
    // 2. Konversi ke WebP via ImageMagick (resize 512x512)
    // 3. Upload ke WhatsApp
    // 4. Kirim sebagai StickerMessage
    const success = conn.sendSticker(msg.from, mediaData);

    if (!success) {
      conn.sendMessage(msg.from, '❌ Gagal membuat stiker. Pastikan ImageMagick terinstall.');
    }
  },
};
