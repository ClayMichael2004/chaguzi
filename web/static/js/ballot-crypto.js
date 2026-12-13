(function (root, factory) {
  if (typeof module === "object" && module.exports) {
    module.exports = factory();
  } else {
    root.ChaguziCrypto = factory();
  }
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
  "use strict";

  var cryptoAPI = globalThis.crypto;
  var subtle = cryptoAPI && cryptoAPI.subtle;
  var encoder = new TextEncoder();

  function b64urlToBytes(str) {
    var pad = str.length % 4 === 0 ? "" : "=".repeat(4 - (str.length % 4));
    var b64 = str.replace(/-/g, "+").replace(/_/g, "/") + pad;
    var bin = atob(b64);
    var out = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) {
      out[i] = bin.charCodeAt(i);
    }
    return out;
  }

  function bytesToB64url(bytes) {
    var bin = "";
    for (var i = 0; i < bytes.length; i++) {
      bin += String.fromCharCode(bytes[i]);
    }
    return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }

  function os2ip(bytes) {
    var res = 0n;
    for (var i = 0; i < bytes.length; i++) {
      res = (res << 8n) + BigInt(bytes[i]);
    }
    return res;
  }

  function i2osp(x, len) {
    var out = new Uint8Array(len);
    var v = x;
    for (var i = len - 1; i >= 0; i--) {
      out[i] = Number(v & 0xffn);
      v >>= 8n;
    }
    if (v !== 0n) {
      throw new Error("integer too large for i2osp length");
    }
    return out;
  }

  function modPow(base, exp, mod) {
    var result = 1n;
    var b = base % mod;
    var e = exp;
    while (e > 0n) {
      if ((e & 1n) === 1n) {
        result = (result * b) % mod;
      }
      e >>= 1n;
      b = (b * b) % mod;
    }
    return result;
  }

  function gcd(a, b) {
    var x = a;
    var y = b;
    while (y !== 0n) {
      var t = x % y;
      x = y;
      y = t;
    }
    return x;
  }

  function modInverse(a, m) {
    var m0 = m;
    var x0 = 0n;
    var x1 = 1n;
    var aa = a % m;
    while (aa > 1n) {
      var q = aa / m;
      var t = m;
      m = aa % m;
      aa = t;
      t = x0;
      x0 = x1 - q * x0;
      x1 = t;
    }
    if (x1 < 0n) x1 += m0;
    return x1;
  }

  async function sha384(bytes) {
    var buf = await subtle.digest("SHA-384", bytes);
    return new Uint8Array(buf);
  }

  async function mgf1Sha384(seed, maskLen) {
    var out = new Uint8Array(maskLen);
    var offset = 0;
    var counter = 0;
    while (offset < maskLen) {
      var input = new Uint8Array(seed.length + 4);
      input.set(seed, 0);
      input[seed.length] = (counter >>> 24) & 0xff;
      input[seed.length + 1] = (counter >>> 16) & 0xff;
      input[seed.length + 2] = (counter >>> 8) & 0xff;
      input[seed.length + 3] = counter & 0xff;
      var block = await sha384(input);
      var take = Math.min(block.length, maskLen - offset);
      out.set(block.subarray(0, take), offset);
      offset += take;
      counter++;
    }
    return out;
  }

  // RFC 9474 EMSA-PSS-ENCODE with SHA-384, MGF1-SHA384, sLen = 0 (PSSZERO-Deterministic)
  async function emsaPssEncodeZero(messageBytes, emBits) {
    var emLen = Math.ceil(emBits / 8);
    var hLen = 48;
    var mHash = await sha384(messageBytes);

    var mPrime = new Uint8Array(8 + hLen);
    mPrime.set(mHash, 8);
    var h = await sha384(mPrime);

    var dbLen = emLen - hLen - 1;
    var db = new Uint8Array(dbLen);
    db[dbLen - 1] = 0x01; // PS zeros followed by 0x01, sLen = 0

    var dbMask = await mgf1Sha384(h, dbLen);
    var maskedDB = new Uint8Array(dbLen);
    for (var i = 0; i < dbLen; i++) {
      maskedDB[i] = db[i] ^ dbMask[i];
    }

    var clearBits = 8 * emLen - emBits;
    if (clearBits > 0) {
      maskedDB[0] &= 0xff >>> clearBits;
    }

    var em = new Uint8Array(emLen);
    em.set(maskedDB, 0);
    em.set(h, dbLen);
    em[emLen - 1] = 0xbc;
    return em;
  }

  // Blind a random 32-byte token using RSA modulus N (base64url) and e = 65537.
  async function blindToken(modulusB64, tokenBytes) {
    var nBytes = b64urlToBytes(modulusB64);
    var kLen = nBytes.length;
    var n = os2ip(nBytes);
    var e = 65537n;
    var emBits = kLen * 8 - 1;

    var em = await emsaPssEncodeZero(tokenBytes, emBits);
    var m = os2ip(em);
    if (m >= n || gcd(m, n) !== 1n) {
      throw new Error("encoded message not coprime to RSA modulus");
    }

    var r = 0n;
    var randBytes = new Uint8Array(kLen);
    while (true) {
      cryptoAPI.getRandomValues(randBytes);
      r = os2ip(randBytes) % n;
      if (r > 1n && gcd(r, n) === 1n) {
        break;
      }
    }

    var rInv = modInverse(r, n);
    var x = modPow(r, e, n);
    var z = (m * x) % n;

    return {
      blindedMsgB64: bytesToB64url(i2osp(z, kLen)),
      inv: rInv,
      kLen: kLen,
      n: n,
      em: em
    };
  }

  function finalizeBlindSignature(state, blindSigB64) {
    var z = os2ip(b64urlToBytes(blindSigB64));
    var s = (z * state.inv) % state.n;
    return bytesToB64url(i2osp(s, state.kLen));
  }

  // ECIES P-256 + HKDF-SHA256 + AES-256-GCM matching internal/crypto/seal.go
  async function sealBallot(electionPubB64, electionID, positionID, payloadObj) {
    var pubBytes = b64urlToBytes(electionPubB64);
    var recipientPub = await subtle.importKey(
      "raw",
      pubBytes,
      { name: "ECDH", namedCurve: "P-256" },
      false,
      []
    );

    var ephem = await subtle.generateKey(
      { name: "ECDH", namedCurve: "P-256" },
      true,
      ["deriveBits"]
    );

    var ephemPubRaw = new Uint8Array(await subtle.exportKey("raw", ephem.publicKey));
    var sharedBits = await subtle.deriveBits(
      { name: "ECDH", public: recipientPub },
      ephem.privateKey,
      256
    );

    var hkdfKey = await subtle.importKey(
      "raw",
      sharedBits,
      "HKDF",
      false,
      ["deriveKey"]
    );

    var aesKey = await subtle.deriveKey(
      {
        name: "HKDF",
        hash: "SHA-256",
        salt: encoder.encode(electionID),
        info: encoder.encode("chaguzi-ballot-v1")
      },
      hkdfKey,
      { name: "AES-GCM", length: 256 },
      false,
      ["encrypt"]
    );

    var iv = new Uint8Array(12);
    cryptoAPI.getRandomValues(iv);

    var aad = encoder.encode(electionID + ":" + positionID);
    var plaintext = encoder.encode(JSON.stringify(payloadObj));

    var ct = new Uint8Array(
      await subtle.encrypt(
        { name: "AES-GCM", iv: iv, additionalData: aad, tagLength: 128 },
        aesKey,
        plaintext
      )
    );

    var out = new Uint8Array(ephemPubRaw.length + iv.length + ct.length);
    out.set(ephemPubRaw, 0);
    out.set(iv, ephemPubRaw.length);
    out.set(ct, ephemPubRaw.length + iv.length);
    return bytesToB64url(out);
  }

  function randomTokenBytes() {
    var b = new Uint8Array(32);
    cryptoAPI.getRandomValues(b);
    return b;
  }

  return {
    b64urlToBytes: b64urlToBytes,
    bytesToB64url: bytesToB64url,
    randomTokenBytes: randomTokenBytes,
    blindToken: blindToken,
    finalizeBlindSignature: finalizeBlindSignature,
    sealBallot: sealBallot
  };
});
