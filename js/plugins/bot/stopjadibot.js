'use strict';

// ═══════════════════════════════════════════════════════════════════
//  Plugin: stopjadibot — Hentikan dan hapus sub-bot
// ═══════════════════════════════════════════════════════════════════

module.exports = {
  name: 'stopjadibot',
  command: ['stopjadibot', 'stopjadi', 'sjb'],
  category: 'jadibot',
  description: 'Hentikan dan hapus sub-bot milikmu',
  isOwner: false,

  handler: function (msg, { conn, jadibotMgr, text, prefix }) {
    const phone = (text || '').replace(/[^0-9]/g, '');

    if (!phone) {
      conn.sendMessage(msg.from, '✦ ⚠️ *Data Kosong*\n◦ Masukkan nomor jadibot yang ingin dihapus.\n◦ Contoh: *' + prefix + 'stopjadibot 6281234567890*');
      return;
    }

    // Cek kepemilikan (kecuali owner bot utama)
    const botInfo = jadibotMgr.getByOwner(msg.sender);
    if (botInfo && botInfo.phone !== phone && !msg.isOwner) {
      conn.sendMessage(msg.from, '✦ 🚫 *Akses Ditolak!*\n◦ Kamu hanya bisa menghapus jadibot milikmu sendiri.');
      return;
    }

    const result = jadibotMgr.stopBot(phone);

    if (result.success) {
      conn.sendMessage(msg.from, '✦ ✅ *' + result.message + '*');
    } else {
      conn.sendMessage(msg.from, '✦ ❌ *Gagal*\n◦ ' + result.message);
    }
  },
};
