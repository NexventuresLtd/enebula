"""
Enebula — QR sticker generator
================================

Generates a printable QR sticker per charger, encoding the guest URL
    <base-url>/charge/<charger-code>
so a guest scans it and lands straight on that charger's top-up/charge page.

Usage
-----
    # all chargers in the database:
    python -m scripts.generate_qr --base-url https://charge.enebula.rw

    # specific codes, without touching the database:
    python -m scripts.generate_qr --base-url https://charge.enebula.rw \
        --codes DOVE-01,DOVE-02

    # custom output folder:
    python -m scripts.generate_qr --base-url https://charge.enebula.rw --out stickers

Each sticker is <code>.png in the output folder, with the charger code printed
beneath the QR so installers can match sticker to bay.
"""

import argparse
import os
import sys

# Allow running as a plain script (python scripts/generate_qr.py) too.
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

import qrcode
from PIL import Image, ImageDraw, ImageFont


def _build_url(base_url: str, code: str) -> str:
    return f"{base_url.rstrip('/')}/charge/{code}"


def _font(size: int):
    """Try a few common TrueType fonts; fall back to PIL's default."""
    for name in ("arial.ttf", "DejaVuSans-Bold.ttf", "DejaVuSans.ttf"):
        try:
            return ImageFont.truetype(name, size)
        except OSError:
            continue
    return ImageFont.load_default()


def make_sticker(code: str, url: str, caption: str = "") -> Image.Image:
    """Return a sticker image: QR + the charger code + an optional caption."""
    qr = qrcode.QRCode(
        version=None,
        error_correction=qrcode.constants.ERROR_CORRECT_M,
        box_size=10,
        border=2,
    )
    qr.add_data(url)
    qr.make(fit=True)
    qr_img = qr.make_image(fill_color="black", back_color="white").convert("RGB")

    qw, qh = qr_img.size
    pad = 28
    code_font = _font(48)
    cap_font = _font(22)

    code_h = 60
    cap_h = 32 if caption else 0
    W = qw + pad * 2
    H = qh + pad + code_h + cap_h + pad

    canvas = Image.new("RGB", (W, H), "white")
    canvas.paste(qr_img, (pad, pad))
    draw = ImageDraw.Draw(canvas)

    def centered(text, y, font, fill):
        bbox = draw.textbbox((0, 0), text, font=font)
        tw = bbox[2] - bbox[0]
        draw.text(((W - tw) / 2, y), text, font=font, fill=fill)

    centered(code, pad + qh + 6, code_font, "black")
    if caption:
        centered(caption, pad + qh + 6 + code_h, cap_font, (90, 90, 90))

    return canvas


def chargers_from_db():
    """Yield (code, caption) for every charger in the database."""
    from app.database import SessionLocal
    from app.models import Charger, Property
    db = SessionLocal()
    try:
        for c in db.query(Charger).order_by(Charger.code).all():
            prop = db.query(Property).filter(
                Property.id == c.property_id).first()
            caption = " · ".join(filter(None, [
                c.name, prop.name if prop else None]))
            yield c.code, caption
    finally:
        db.close()


def main():
    ap = argparse.ArgumentParser(description="Generate Enebula charger QR stickers.")
    ap.add_argument("--base-url", required=True,
                    help="Public base URL, e.g. https://charge.enebula.rw")
    ap.add_argument("--out", default="qr_codes",
                    help="Output folder (default: qr_codes)")
    ap.add_argument("--codes", default="",
                    help="Comma-separated charger codes; if omitted, all "
                         "chargers in the database are used.")
    args = ap.parse_args()

    os.makedirs(args.out, exist_ok=True)

    if args.codes.strip():
        items = [(c.strip(), "") for c in args.codes.split(",") if c.strip()]
    else:
        items = list(chargers_from_db())
        if not items:
            print("No chargers found in the database. Pass --codes, or seed "
                  "the database first (python -m app.init_db).")
            return

    for code, caption in items:
        url = _build_url(args.base_url, code)
        sticker = make_sticker(code, url, caption)
        path = os.path.join(args.out, f"{code}.png")
        sticker.save(path)
        print(f"  {code}  ->  {url}   ({path})")

    print(f"\nDone. {len(items)} sticker(s) written to '{args.out}/'.")


if __name__ == "__main__":
    main()
