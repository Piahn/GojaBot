'use strict';

// ═══════════════════════════════════════════════════════════════════
//  Plugin: listjadibot — Lihat daftar semua sub-bot
// ═══════════════════════════════════════════════════════════════════

module.exports = {
  name: 'listjadibot',
  command: ['listjadibot', 'listjadi', 'ljb'],
  category: 'jadibot',
  description: 'Lihat daftar semua sub-bot terdaftar',
  isOwner: false,

  handler: function (msg, { conn, jadibotMgr, prefix }) {
    const list = jadibotMgr.listBots();

    if (!list || list.length === 0) {
      conn.sendMessage(msg.from, '✦ 📋 *Daftar JadiBot*\n◦ Belum ada sub-bot yang terdaftar.');
      return;
    }

    let output = '✦ 📋 *Daftar JadiBot* (' + list.length + ' bot)\n\n';

    for (let i = 0; i < list.length; i++) {
      const bot = list[i];
      const statusIcon = bot.status === 'connected' ? '🟢' : '🔴';
      const ownerNum = bot.owner ? bot.owner.replace(/@.+/, '') : '-';
      
      output += '┌ 📱 *' + (i + 1) + '.* UID: ' + (bot.keyId || '-') + '\n';
      output += '│  ◦ Status: ' + statusIcon + ' *' + (bot.status || 'unknown') + '*\n';
      output += '│  ◦ Bot: wa.me/' + bot.phone + '\n';
      output += '│  ◦ Owner: wa.me/' + ownerNum + '\n';
      output += '│  ◦ Total Group: ' + (bot.listgc || 0) + '\n';
      output += '└  ◦ Sejak: ' + new Date(bot.createdAt).toLocaleString('id-ID') + '\n\n';
    }

    output += '💡 Untuk menghapus: *' + prefix + 'stopjadibot <nomor>*';

    conn.sendMessage(msg.from, output);
  },
};
