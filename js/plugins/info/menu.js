'use strict';

// ═══════════════════════════════════════════════════════════════════
//  Plugin: menu — Menampilkan daftar plugin yang tersedia
//  Daftar diambil otomatis dari registry plugins (bukan hardcoded)
// ═══════════════════════════════════════════════════════════════════

const categoryEmojis = {
  tools: '🔧',
  info: 'ℹ️',
  owner: '👑',
  group: '👥',
  downloader: '📥',
  ai: '🤖',
  uncategorized: '📦',
};

module.exports = {
  name: 'menu',
  command: ['menu', 'help', 'h'],
  category: 'info',
  description: 'Menampilkan daftar fitur bot',

  handler: function(msg, { conn, plugins, prefix }) {
    // Group plugins by category
    const categories = {};
    for (let i = 0; i < plugins.length; i++) {
      const p = plugins[i];
      const cat = p.category || 'uncategorized';
      if (!categories[cat]) categories[cat] = [];
      categories[cat].push(p);
    }

    // Build menu text
    let text = '╭──「 *' + BOT_CONFIG.name + '* 」\n';
    text += '│ ◦ Prefix: *' + prefix + '*\n';
    text += '│ ◦ Runtime: Go + Goja JS\n';
    text += '│ ◦ Plugins: *' + plugins.length + '*\n';
    text += '╰──────────────\n\n';

    const catKeys = Object.keys(categories);
    for (let c = 0; c < catKeys.length; c++) {
      const cat = catKeys[c];
      const emoji = categoryEmojis[cat] || '📦';
      const catPlugins = categories[cat];

      text += '╭──「 ' + emoji + ' *' + cat.toUpperCase() + '* 」\n';
      for (let p = 0; p < catPlugins.length; p++) {
        const plugin = catPlugins[p];
        const cmds = plugin.command.map(function(cmd) { return prefix + cmd; }).join(', ');
        text += '│ ◦ ' + cmds;
        if (plugin.description) text += ' — ' + plugin.description;
        text += '\n';
      }
      text += '╰──────────────\n\n';
    }

    text += '💡 Ketik *' + prefix + 'help <command>* untuk detail fitur.';

    conn.sendMessage(msg.from, text);
  },
};
