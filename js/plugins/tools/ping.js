'use strict';

// ═══════════════════════════════════════════════════════════════════
//  Plugin: ping — Cek kecepatan respon bot, database, dan info runtime
// ═══════════════════════════════════════════════════════════════════

module.exports = {
  name: 'ping',
  command: ['ping', 'p', 'speed'],
  category: 'tools',
  description: 'Cek kecepatan respon bot, database, dan info runtime',
  isOwner: false,
  isGroup: false,
  isRegistered: false,

  handler: function(msg, { conn, db }) {
    // 1. Bot Speed
    const startTime = Date.now();
    const msgId = conn.sendMessage(msg.from, '🏓 Pinging...');
    const endTime = Date.now();
    const botSpeed = ((endTime - startTime) / 1000).toFixed(3);

    // 2. Database Speed — MongoDB ping latency
    const dbSpeed = db.ping();
    const dbHost = dbSpeed < 0 ? 'Not connected / Error' : 'MongoDB';
    const dbSpeedTxt = dbSpeed < 0 ? '-' : dbSpeed;

    // 3. Bot Version (Dummy commit hash untuk tampilan)
    const now = new Date();
    const dateCode = `b-${now.getFullYear().toString().slice(-2)}${String(now.getMonth() + 1).padStart(2, '0')}${String(now.getDate()).padStart(2, '0')}`;
    const commitHash = Math.random().toString(36).substring(2, 9);
    const buildHash = `#${Math.random().toString(16).substring(2, 9)}`;
    const botVersion = `${dateCode}_${commitHash}_${buildHash}`;

    // 4. Uptime
    const uptime = process.uptime();
    const days = Math.floor(uptime / 86400);
    const hours = Math.floor((uptime % 86400) / 3600);
    const minutes = Math.floor((uptime % 3600) / 60);
    const seconds = Math.floor(uptime % 60);

    // 5. Memory 
    const mem = process.memoryUsage();
    const heapUsed = (mem.heapUsed / 1024 / 1024).toFixed(2);
    const rss = (mem.rss / 1024 / 1024).toFixed(2);

    // 6. Detect Runtime
    const isGoja = typeof process !== 'undefined' && process.version.indexOf('go') !== -1;
    const runtimeName = isGoja ? 'Goja + Go' : 'Node';
    const runtimeVersion = process.version;

    const pingMsg = `Pong!!!!
Bot Speed: *${botSpeed} _Second_*

Database Speed: *${dbSpeedTxt} _ms_ [ ${dbHost} ]*
Bot Version: *${botVersion}*

⏱️ Uptime: *${days}d ${hours}h ${minutes}m ${seconds}s*
💾 Heap: *${heapUsed} MB* (RSS: ${rss} MB)
📌 ${runtimeName}: *${runtimeVersion}*`;

    if (msgId) {
      setTimeout(() => {
        conn.sendEdit(msg.from, msgId, pingMsg);
      }, 50);
    } else {
      conn.sendMessage(msg.from, pingMsg);
    }
  },
};
