'use strict';

// ═══════════════════════════════════════════════════════════════════
//  Plugin: owner — Mengirimkan vCard/kontak owner bot
// ═══════════════════════════════════════════════════════════════════

module.exports = {
  name: 'owner',
  command: ['owner', 'creator', 'dev'],
  category: 'info',
  description: 'Menampilkan kontak owner bot',

  handler: function(msg, { conn }) {
    const owners = BOT_CONFIG.ownerNumbers || [];
    const ownerName = BOT_CONFIG.ownerName || 'Owner';

    if (owners.length === 0) {
      conn.sendMessage(msg.from, '❌ Owner belum dikonfigurasi.');
      return;
    }

    // Kirim vCard untuk setiap owner
    for (let i = 0; i < owners.length; i++) {
      const phone = owners[i];
      const name = ownerName + (owners.length > 1 ? ' ' + (i + 1) : '');

      // conn.sendContact() memanggil Go yang membuat vCard dan
      // mengirimnya sebagai ContactMessage via whatsmeow
      conn.sendContact(msg.from, name, phone);
    }

    conn.sendMessage(msg.from,
      '👑 *Owner ' + BOT_CONFIG.name + '*\n\n' +
      'Hubungi owner jika ada pertanyaan atau masalah.'
    );
  },
};
