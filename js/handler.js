'use strict';

// ═══════════════════════════════════════════════════════════════════
//  handler.js — Entry Point JavaScript untuk GojaBot
//
//  File ini dieksekusi oleh Goja VM di dalam Go.
//  Semua variabel global (conn, db, log, BOT_CONFIG, dll)
//  sudah di-bind dari Go sebelum file ini dieksekusi.
//
//  Alur:
//  1. Go memanggil handleMessage(rawMsg) dengan object pesan mentah
//  2. serialize() mengubah object mentah → format yang rapi & mudah diakses
//  3. Cek prefix — jika tidak ada prefix, abaikan pesan
//  4. Route ke plugin yang sesuai berdasarkan nama command
//  5. Plugin memanggil conn.sendMessage(), conn.sendSticker(), dll
//  6. Eksekusi kembali ke Go secara native
// ═══════════════════════════════════════════════════════════════════

// ─── Plugin Registry ──────────────────────────────────────────────
// Plugins di-load dari folder plugins/ menggunakan CommonJS require()
// TIDAK ada switch-case — setiap plugin mendeklarasikan command-nya sendiri.

const plugins = [];

/**
 * loadPlugins — Memuat semua plugin dari folder plugins/
 * Dipanggil sekali saat handler.js pertama kali di-load.
 */
function loadPlugins() {
  plugins.length = 0; // Clear existing plugins array
  const pluginDir = getPluginDir();
  
  function scan(dir) {
    const entries = readDir(dir);
    for (let i = 0; i < entries.length; i++) {
      const entry = entries[i];
      const fullPath = dir + '/' + entry.name;
      
      if (entry.isDir) {
        scan(fullPath); // Recursive call
        continue;
      }
      
      if (!entry.name.endsWith('.js')) continue;

      try {
        const plugin = require(fullPath);

        // Validasi struktur plugin
        if (!plugin || typeof plugin.handler !== 'function' || !plugin.command) {
          log('warn', 'Skip plugin ' + entry.name + ': missing handler or command');
          continue;
        }

        // Normalize command ke array
        const commands = Array.isArray(plugin.command) ? plugin.command : [plugin.command];

        plugins.push({
          name: plugin.name || entry.name.replace('.js', ''),
          command: commands.map(function(c) { return c.toLowerCase(); }),
          category: plugin.category || 'uncategorized',
          description: plugin.description || '',
          isOwner: plugin.isOwner || false,
          isGroup: plugin.isGroup || false,
          isPrivate: plugin.isPrivate || false,
          handler: plugin.handler,
          filePath: fullPath,
        });

        log('info', '✓ Plugin loaded: ' + (plugin.name || entry.name) + ' [' + commands.join(', ') + ']');
      } catch (err) {
        log('error', '✗ Failed to load ' + entry.name + ': ' + err.message);
      }
    }
  }

  scan(pluginDir);
  log('info', 'Total plugins loaded: ' + plugins.length);
}

// Bind reload func to global so plugins can call it
this.reloadPlugins = function() {
  log('info', 'Reloading plugins...');
  if (typeof clearRequireCache !== 'undefined') {
    clearRequireCache();
  }
  loadPlugins();
  return plugins.length;
};

// ═══════════════════════════════════════════════════════════════════
//  SERIALIZE — Menyederhanakan object pesan mentah dari Go
//
//  Terinspirasi dari serialize Leena:
//  - Flatten semua field penting ke level atas
//  - Parse command, args, text dari body
//  - Deteksi prefix
//  - Cek owner status
//  - Handle quoted message
// ═══════════════════════════════════════════════════════════════════

/**
 * serialize — Konversi rawMsg dari Go → object yang rapi untuk plugin
 * @param {Object} rawMsg - Object dari Go (hasil serializeMessage di goja_engine.go)
 * @returns {Object} - Serialized message siap digunakan plugin
 */
function serialize(rawMsg) {
  const msg = {};

  // ── Basic Info ──
  msg.id = rawMsg.id || '';
  msg.from = rawMsg.from || '';
  msg.sender = rawMsg.sender || '';
  msg.senderNumber = rawMsg.senderNumber || '';
  msg.lid = rawMsg.senderLid || '';
  msg.pushName = rawMsg.pushName || '';
  msg.isGroup = rawMsg.isGroup || false;
  msg.isFromMe = rawMsg.isFromMe || false;
  msg.timestamp = rawMsg.timestamp || Date.now();
  msg.body = (rawMsg.body || '').trim();
  msg.messageType = rawMsg.messageType || 'unknown';
  msg.media = rawMsg.media || null;
  msg.quoted = rawMsg.quoted || null;
  msg.isEdited = rawMsg.isEdited || false;
  msg.mentionedJids = rawMsg.mentionedJids || [];

  // Simpan raw reference untuk downloadMedia
  msg._rawMsg = rawMsg;

  // ── Group Data dari MongoDB ──
  let groupData = null;
  if (msg.isGroup && typeof db !== 'undefined') {
    groupData = db.getGroup(msg.from);
    if (!groupData) {
      // Auto-register grup baru
      db.upsertGroup(msg.from, { name: '', prefix: BOT_CONFIG.prefix });
      groupData = { prefix: BOT_CONFIG.prefix };
    }
  }
  msg.groupData = groupData;

  // ── Prefix Resolution ──
  // Grup bisa punya prefix sendiri (dari MongoDB), fallback ke default
  const prefix = (groupData && groupData.prefix) ? groupData.prefix : BOT_CONFIG.prefix;
  msg.prefix = prefix;

  // ── Command Parsing ──
  const body = msg.body;
  msg.isCommand = body.length > prefix.length &&
                  body.startsWith(prefix) &&
                  body.charAt(prefix.length) !== ' ';

  if (msg.isCommand) {
    const withoutPrefix = body.slice(prefix.length).trim();
    const parts = withoutPrefix.split(/\s+/);
    msg.command = parts[0].toLowerCase();
    msg.args = parts.slice(1);
    msg.text = parts.slice(1).join(' ');
  } else {
    msg.command = '';
    msg.args = [];
    msg.text = body;
  }

  // ── Owner Check ──
  // Multi-owner: cek apakah sender ada di daftar owner
  const ownerNumbers = BOT_CONFIG.ownerNumbers || [];
  let isOwner = msg.isFromMe;
  for (let i = 0; i < ownerNumbers.length; i++) {
    if (String(ownerNumbers[i]) === String(msg.senderNumber)) {
      isOwner = true;
      break;
    }
  }
  msg.isOwner = isOwner;

  return msg;
}

// ═══════════════════════════════════════════════════════════════════
//  HANDLE MESSAGE — Fungsi utama yang dipanggil dari Go
// ═══════════════════════════════════════════════════════════════════

/**
 * handleMessage — Entry point utama, dipanggil dari Go setiap ada pesan masuk.
 * @param {Object} rawMsg - Object pesan mentah dari Go (goja_engine.go)
 */
function handleMessage(rawMsg) {
  // 1. Serialize pesan mentah
  const msg = serialize(rawMsg);

  // Skip edited messages
  if (msg.isEdited) return;

  // 2. Cek apakah ada prefix — jika tidak, abaikan
  if (!msg.isCommand) return;

  // 3. Cari plugin yang cocok dengan command
  let matchedPlugin = null;
  for (let i = 0; i < plugins.length; i++) {
    if (plugins[i].command.indexOf(msg.command) !== -1) {
      matchedPlugin = plugins[i];
      break;
    }
  }

  // Tidak ada plugin yang cocok — abaikan
  if (!matchedPlugin) return;

  // 4. Permission checks
  if (matchedPlugin.isOwner && !msg.isOwner) {
    conn.sendMessage(msg.from, '⛔ Fitur ini hanya untuk owner bot.');
    return;
  }

  if (matchedPlugin.isGroup && !msg.isGroup) {
    conn.sendMessage(msg.from, '⛔ Fitur ini hanya bisa digunakan di dalam grup.');
    return;
  }

  if (matchedPlugin.isPrivate && msg.isGroup) {
    conn.sendMessage(msg.from, '⛔ Fitur ini hanya bisa digunakan di chat pribadi.');
    return;
  }

  // 5. Execute plugin handler
  log('info', 'Executing: ' + matchedPlugin.name + ' [' + msg.command + '] from ' + msg.senderNumber);

  try {
    matchedPlugin.handler(msg, {
      conn: conn,
      db: typeof db !== 'undefined' ? db : null,
      jadibotMgr: typeof jadibotMgr !== 'undefined' ? jadibotMgr : null,
      plugins: plugins,
      args: msg.args,
      text: msg.text,
      prefix: msg.prefix,
      command: msg.command,
    });
  } catch (err) {
    log('error', 'Error in plugin ' + matchedPlugin.name + ': ' + err.message);
    conn.sendMessage(
      msg.from,
      '❌ Error pada perintah *' + msg.prefix + msg.command + '*:\n```' + err.message + '```'
    );
  }
}

// ─── Load plugins saat handler.js pertama kali dieksekusi ──────────
loadPlugins();

// ─── Export ────────────────────────────────────────────────────────
module.exports = {
  handleMessage: handleMessage,
  serialize: serialize,
  plugins: plugins,
};
