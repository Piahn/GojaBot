'use strict';

// ═══════════════════════════════════════════════════════════════════
//  Metadata encode/decode — Sama persis dengan Leena metadata.js
//  Digunakan untuk menyembunyikan metadata di pesan WhatsApp
//  (e.g. command routing via reply)
//
//  Algorithm: Base64(ROT13(Base64(text))) dan sebaliknya
//  Binding dari Go: metadataEncode() dan metadataDecode()
// ═══════════════════════════════════════════════════════════════════

module.exports = {
  encode: function(text) {
    return metadataEncode(text);
  },
  decode: function(text) {
    return metadataDecode(text);
  }
};
