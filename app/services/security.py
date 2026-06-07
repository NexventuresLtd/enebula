"""
Enebula EV Charging Platform — Secret Hashing
==============================================

One place for hashing and verifying secrets (manager passwords, wallet PINs).

Hashing uses bcrypt. Verification is backward-compatible with two legacy
formats so existing accounts keep working during the migration:

  1. bcrypt           — "$2b$..."                         (current)
  2. legacy PBKDF2    — "<32-hex-salt>$<64-hex-digest>"   (old manager pw)
  3. legacy plaintext — anything else                     (old wallet PIN)

`needs_rehash()` reports when a stored value is in a legacy format, so callers
can transparently upgrade it on the next successful verify (opportunistic
rehash — no forced password reset needed).
"""

import hashlib
import hmac
import re

import bcrypt

# 32 hex chars, "$", then hex digest — the old _hash_password() format.
_PBKDF2_RE = re.compile(r"^[0-9a-f]{32}\$[0-9a-f]+$")

# bcrypt limits the input to 72 bytes; longer inputs are silently truncated.
# Pre-hash with SHA-256 so arbitrarily long passwords are fully covered.
def _prep(plain: str) -> bytes:
    return hashlib.sha256(plain.encode("utf-8")).digest()


def hash_secret(plain: str) -> str:
    """Return a bcrypt hash of `plain` (safe to store)."""
    return bcrypt.hashpw(_prep(plain), bcrypt.gensalt()).decode("utf-8")


def _is_bcrypt(stored: str) -> bool:
    return stored.startswith("$2a$") or stored.startswith("$2b$") \
        or stored.startswith("$2y$")


def verify_secret(plain: str, stored: str) -> bool:
    """Check `plain` against a stored hash, transparently handling the two
    legacy formats. Constant-time where it matters."""
    if not stored:
        return False

    if _is_bcrypt(stored):
        try:
            return bcrypt.checkpw(_prep(plain), stored.encode("utf-8"))
        except (ValueError, TypeError):
            return False

    if _PBKDF2_RE.match(stored):
        # Legacy PBKDF2-HMAC-SHA256 with the salt prepended.
        salt, dk_hex = stored.split("$", 1)
        dk = hashlib.pbkdf2_hmac("sha256", plain.encode(), salt.encode(), 100_000)
        return hmac.compare_digest(dk.hex(), dk_hex)

    # Legacy plaintext (old wallet PINs). Constant-time compare.
    return hmac.compare_digest(plain, stored)


def needs_rehash(stored: str) -> bool:
    """True when `stored` is a legacy (non-bcrypt) format and should be
    upgraded to bcrypt on the next successful verify."""
    return not _is_bcrypt(stored or "")
