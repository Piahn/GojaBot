'use strict';

// ═══════════════════════════════════════════════════════════════════
//  Plugin: execute — Eksekusi perintah shell/terminal
//  Desain output mengikuti Leena
// ═══════════════════════════════════════════════════════════════════

module.exports = {
  name: 'execute',
  command: ['exec', 'sh', '$'],
  category: 'owner',
  description: 'Eksekusi perintah shell/terminal (Owner Only)',
  isOwner: true,

  handler: function (msg, { conn }) {
    if (!msg.text) {
      conn.sendMessage(msg.from, '❌ Masukkan perintah shell yang ingin dieksekusi.');
      return;
    }

    // Kirim "⚙️ Executing..." dulu, lalu jalankan command
    conn.sendMessage(msg.from, '⚙️ Executing...');

    // execShell() — Go os/exec dengan timeout 60 detik
    const res = execShell(msg.text);

    let output = '';

    if (res.stdout && res.stdout.trim()) {
      output += res.stdout.trim() + '\n';
    }

    if (res.stderr && res.stderr.trim()) {
      if (output) output += '\n';
      output += '*STDERR:*\n' + res.stderr.trim();
    }

    if (res.error && !res.stdout && !res.stderr) {
      // Error tanpa output apapun
      let errOutput = '❌ *ERROR*\n\n';
      errOutput += '*MESSAGE:*\n' + res.error;
      conn.sendMessage(msg.from, errOutput);
      return;
    }

    if (!output.trim()) {
      output = '_(No Output)_';
    }

    // WhatsApp text chunking — potong jika terlalu panjang
    if (output.length > 40000) {
      output = output.substring(0, 40000) + '\n\n... (Output terpotong karena terlalu panjang!)';
    }

    conn.sendMessage(msg.from, output.trim());
  },
};
