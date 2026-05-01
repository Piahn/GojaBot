'use strict';

const metadata = require('lib/metadata.js');

// ═══════════════════════════════════════════════════════════════════
//  Plugin: jadibot — Daftarkan nomor sebagai sub-bot
//  Desain UI mengikuti Leena — metadata reply system
// ═══════════════════════════════════════════════════════════════════

module.exports = {
  name: 'jadibot',
  command: ['jadibot', 'jadi', 'serbot'],
  category: 'jadibot',
  description: 'Daftarkan nomor sebagai sub-bot (jadibot)',
  isOwner: false,

  handler: function (msg, { conn, jadibotMgr, text, args, prefix }) {
    // ─── Metadata Reply Handler ──────────────────
    // Ketika user me-reply pesan yang berisi metadata (pilih metode 1 atau 2)
    if (msg.quoted && msg.quoted.body && msg.quoted.body.indexOf('metadata') !== -1 && msg.quoted.body.indexOf('𝙋𝙄𝙇𝙄𝙃 𝙈𝙀𝙏𝙊𝘿𝙀') !== -1) {
      const parts = msg.body.trim().split(/\s+/);
      const choice = parseInt(parts[0]);
      const replyPhone = parts[1] ? parts[1].replace(/[^0-9]/g, '') : msg.senderNumber;

      if (choice === 1 || choice === 2) {
        // Kedua metode menggunakan pairing code di GojaBot (native whatsmeow)
        const msgId = conn.sendMessage(msg.from, '✦ ⏳ *Memproses...*\n◦ Mendaftarkan sub-bot ' + replyPhone);

        const result = jadibotMgr.addBot(replyPhone, msg.sender);

        if (result.success) {
          let response = '✦ ✅ *' + result.message + '*\n';
          response += '◦ *ID:* ' + result.keyId + '\n';
          response += '◦ *Pairing Code:* *' + result.pairCode + '*\n\n';
          response += '✦ 💡 *Cara Pairing*\n';
          response += '◦ Buka WhatsApp di HP target\n';
          response += '◦ Pergi ke: ⋮ → *Perangkat Tertaut* → *Tautkan Perangkat*\n';
          response += '◦ Masukkan kode di atas\n\n';
          response += '✦ 📌 *Info*\n';
          response += '◦ Session permanen & auto-reconnect aktif.';

          // Edit pesan "Memproses..." dengan hasil
          if (msgId) {
            conn.sendEdit(msg.from, msgId, response);
          } else {
            conn.sendMessage(msg.from, response);
          }
        } else {
          const errMsg = '✦ ❌ *Gagal*\n◦ ' + result.message;
          if (msgId) {
            conn.sendEdit(msg.from, msgId, errMsg);
          } else {
            conn.sendMessage(msg.from, errMsg);
          }
        }
        return;
      }

      conn.sendMessage(msg.from, '✦ ❌ *Pilihan tidak valid!*\n◦ Pastikan kamu membalas dengan angka 1 atau 2.');
      return;
    }

    // ─── Sub-command: pair ────────────────────────
    const subCommand = (args[0] || '').toLowerCase();
    const phone = args[1] || '';

    if (subCommand === 'pair') {
      if (!phone) {
        conn.sendMessage(msg.from, '✦ ⚠️ *Data Kosong*\n◦ Masukkan nomor target.\n◦ Contoh: *' + prefix + 'jadibot pair 6281234567890*');
        return;
      }

      const cleanPhone = phone.replace(/[^0-9]/g, '');
      const msgId = conn.sendMessage(msg.from, '✦ ⏳ *Memproses Pair...*\n◦ Nomor: ' + cleanPhone);

      const result = jadibotMgr.addBot(cleanPhone, msg.sender);

      if (result.success) {
        const response = '✦ ✅ *Sukses 𝙋𝙖𝙞𝙧𝙞𝙣𝙜 𝘾𝙤𝙙𝙚*\n◦ Pairing code untuk ' + cleanPhone + ': *' + result.pairCode + '*\n◦ *ID:* ' + result.keyId;
        if (msgId) {
          conn.sendEdit(msg.from, msgId, response);
        } else {
          conn.sendMessage(msg.from, response);
        }
      } else {
        const errMsg = '✦ ❌ *Gagal*\n◦ ' + result.message;
        if (msgId) {
          conn.sendEdit(msg.from, msgId, errMsg);
        } else {
          conn.sendMessage(msg.from, errMsg);
        }
      }
      return;
    }

    // ─── Direct register (dengan nomor langsung) ──
    const targetPhone = subCommand.replace(/[^0-9]/g, '') || (text || '').replace(/[^0-9]/g, '') || '';

    if (targetPhone) {
      const msgId = conn.sendMessage(msg.from, '✦ ⏳ *Memproses...*\n◦ Mendaftarkan sub-bot ' + targetPhone);

      const result = jadibotMgr.addBot(targetPhone, msg.sender);

      if (result.success) {
        let response = '✦ ✅ *' + result.message + '*\n';
        response += '◦ *ID:* ' + result.keyId + '\n';
        response += '◦ *Pairing Code:* *' + result.pairCode + '*\n\n';
        response += '✦ 💡 *Cara Pairing*\n';
        response += '◦ Buka WhatsApp di HP target\n';
        response += '◦ Masukkan kode pairing di atas.\n\n';
        response += '✦ 📌 Session permanen & auto-reconnect aktif.';

        if (msgId) {
          conn.sendEdit(msg.from, msgId, response);
        } else {
          conn.sendMessage(msg.from, response);
        }
      } else {
        const errMsg = '✦ ❌ *Pendaftaran Gagal*\n◦ ' + result.message;
        if (msgId) {
          conn.sendEdit(msg.from, msgId, errMsg);
        } else {
          conn.sendMessage(msg.from, errMsg);
        }
      }
      return;
    }

    // ─── Default: show rules + metadata reply menu ──
    const totalBot = jadibotMgr.totalBots();
    const maxBot = 20;

    const metadataStr = metadata.encode(prefix + 'jadibot|' + prefix + 'jadibot');

    // Kirim rules dulu
    conn.sendMessage(
      msg.from,
      '✦ 𝗝𝗔𝗗𝗜𝗕𝗢𝗧 𝗦𝗬𝗦𝗧𝗘𝗠 ✦\n\n' +
      '┌ 📌 𝙏𝙖𝙩𝙖 𝙏𝙚𝙧𝙩𝙞𝙗 𝙇𝙖𝙮𝙖𝙣𝙖𝙣\n' +
      '│  ◦ Dilarang keras menyewakan bot (Gratis!).\n' +
      '│  ◦ Gunakan fungsi dan layanan dengan bijak.\n' +
      '│  ◦ Tetap rendah hati setelah jadi Pemilik.\n' +
      '│  ◦ Pelanggaran akan di-banned permanen.\n' +
      '├ 🖥️ 𝙎𝙩𝙖𝙩𝙪𝙨 𝙎𝙡𝙤𝙩\n' +
      '└  Total: *' + totalBot + ' / ' + maxBot + '*\n\n' +
      '┌ 🚀 𝘾𝙖𝙧𝙖 𝙈𝙚𝙣𝙙𝙖𝙛𝙩𝙖𝙧\n' +
      '│  ◦ *' + prefix + 'jadibot pair <nomor>* (Via Pairing Code)\n' +
      '│  ◦ *' + prefix + 'jadibot <nomor>* (Direct register)\n' +
      '└  Atau reply pesan dibawah.\n\n' +
      '┌ ⚙️ 𝙋𝙚𝙧𝙞𝙣𝙩𝙖𝙝 𝙇𝙖𝙞𝙣𝙣𝙮𝙖\n' +
      '│  ◦ *' + prefix + 'listjadibot* — Lihat daftar jadibot\n' +
      '│  ◦ *' + prefix + 'stopjadibot <nomor>* — Hapus jadibot\n' +
      '└  Akses kontrol sesuai kepemilikan.\n\n' +
      '*» 𝘗𝘢𝘴𝘵𝘪𝘬𝘢𝘯 𝘮𝘦𝘮𝘣𝘢𝘤𝘢 𝘢𝘵𝘶𝘳𝘢𝘯 𝘴𝘦𝘣𝘦𝘭𝘶𝘮 𝘮𝘦𝘯𝘥𝘢𝘧𝘵𝘢𝘳!*'
    );

    // Kirim metadata reply menu
    conn.sendMessage(
      msg.from,
      '✦ 𝙋𝙄𝙇𝙄𝙃 𝙈𝙀𝙏𝙊𝘿𝙀 𝙋𝙀𝙉𝘿𝘼𝙁𝙏𝘼𝙍𝘼𝙉 ✦\n\n' +
      '┌ 🔢 *1.* 𝙋𝙖𝙞𝙧𝙞𝙣𝙜 𝘾𝙤𝙙𝙚\n' +
      '│  ◦ Daftar menggunakan kode pairing\n' +
      '│\n' +
      '├ 🔢 *2.* 𝙋𝙖𝙞𝙧𝙞𝙣𝙜 𝘾𝙤𝙙𝙚 (Nomor Lain)\n' +
      '│  ◦ Contoh: *2 628xxx*\n' +
      '└  Reply pesan ini dengan 1 atau 2\n\n' +
      '*» 𝘙𝘦𝘱𝘭𝘺 𝘱𝘦𝘴𝘢𝘯 𝘪𝘯𝘪 𝘥𝘦𝘯𝘨𝘢𝘯 1 𝘢𝘵𝘢𝘶 2 𝘶𝘯𝘵𝘶𝘬 𝘭𝘢𝘯𝘫𝘶𝘵!*\n\n' +
      'metadata: ' + metadataStr
    );
  },
};
