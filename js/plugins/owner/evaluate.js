'use strict';

// ═══════════════════════════════════════════════════════════════════
//  Plugin: evaluate — Eksekusi kode JavaScript di Goja VM
//  Desain output mengikuti Leena
// ═══════════════════════════════════════════════════════════════════

module.exports = {
  name: 'evaluate',
  command: ['ec'],
  category: 'owner',
  description: 'Eksekusi kode JavaScript di Goja VM (Owner Only)',
  isOwner: true,

  handler: function (msg, { conn, db, plugins, args, text, prefix }) {
    if (!msg.text) {
      conn.sendMessage(msg.from, '❌ Masukkan kode JavaScript yang ingin dieksekusi.');
      return;
    }

    // evalJS(code, context) — inject msg, conn, db, dll ke scope eval
    const res = evalJS(msg.text, {
      msg: msg,
      conn: conn,
      db: db,
      plugins: plugins,
      args: args,
      text: text,
      prefix: prefix,
    });

    if (res.error) {
      // Format error seperti Leena — tampilkan stack/message
      let errStr = String(res.error);
      conn.sendMessage(msg.from, '❌ *ERROR*\n\n' + errStr);
      return;
    }

    // Format output — deep inspect style seperti Leena util.inspect
    let result = String(res.result);
    if (result.length > 40000) {
      result = result.substring(0, 40000) + '\n\n... (Output terpotong karena terlalu panjang!)';
    }

    const finalOutput = result + '\n\n*Executed in:* ' + res.time + ' ms';
    conn.sendMessage(msg.from, finalOutput);
  },
};
