"""
Guest web app UI walkthrough — full flow including PIN set, PIN entry,
wrong-PIN feedback, 3-strike lockout, and lockout recovery.

Passes:
  A — new guest: top up -> set PIN -> charge -> receipt
  B — returning: enter PIN (wrong then correct) -> charge -> receipt
  C — lockout: 3 wrong -> locked screen -> top up to unlock -> new PIN

Run with:
    .venv/Scripts/python tests/ui_walkthrough.py
"""

import json
import os
import random
import sys
import time
import urllib.request

from playwright.sync_api import sync_playwright

SCREENSHOTS = os.path.join(os.path.dirname(__file__), "screenshots")
os.makedirs(SCREENSHOTS, exist_ok=True)

BASE     = "http://127.0.0.1:8000"
TEST_PIN = "4242"


def shot(page, name):
    path = os.path.join(SCREENSHOTS, f"{name}.png")
    page.screenshot(path=path, full_page=True)
    print(f"  [screenshot] {name}.png")


def setup_clean_charger():
    try:
        req = urllib.request.urlopen(f"{BASE}/api/chargers/DOVE-01", timeout=3)
        c = json.loads(req.read())
        if c.get("status") != "available":
            for sid in range(1, 60):
                try:
                    r = urllib.request.urlopen(f"{BASE}/api/sessions/{sid}", timeout=2)
                    s = json.loads(r.read())
                    if s.get("charger_code") == "DOVE-01" and s.get("state") == "active":
                        stop = urllib.request.Request(
                            f"{BASE}/api/sessions/{sid}/stop", method="POST")
                        urllib.request.urlopen(stop, timeout=3)
                        print(f"  [setup] stopped stale session #{sid}")
                        break
                except Exception:
                    pass
    except Exception:
        pass


# Fill a 4-box PIN on a given prefix (e.g. prefix="pe" -> #pe-1 .. #pe-4)
def fill_pin(page, prefix, digits):
    # prefix already includes any separator, e.g. "pe-" -> #pe-1, "ps-n" -> #ps-n1
    for i, d in enumerate(digits, 1):
        page.fill(f"#{prefix}{i}", d)
        time.sleep(0.06)


def run():
    issues = []
    phone_raw = f"07{random.randint(10000000, 99999999)}"
    print(f"[setup] phone: {phone_raw}")
    setup_clean_charger()

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=False, args=["--window-size=420,850"])
        ctx  = browser.new_context(viewport={"width": 420, "height": 850},
                                   device_scale_factor=2)
        page = ctx.new_page()

        # ==============================================================
        # PASS A — new guest
        # ==============================================================
        print("\n" + "="*50 + f"\nPASS A — new guest ({phone_raw})\n" + "="*50)

        page.goto(f"{BASE}/charge/DOVE-01")
        page.wait_for_selector("#s-charger.active", timeout=5000)
        shot(page, "A01_charger")

        name  = page.inner_text("#c-name")
        badge = page.inner_text("#c-badge")
        price = page.inner_text("#c-price")
        print(f"  {name} | {badge} | {price}/kWh")
        if "available" not in badge.lower():
            issues.append(f"Charger not available: {badge!r}")

        # Enter phone
        page.fill("#inp-phone", phone_raw)
        page.fill("#inp-name",  "Test User")
        page.click("#btn-check")
        # new guest, zero balance -> wallet (no PIN yet)
        page.wait_for_selector("#s-wallet.active", timeout=5000)
        shot(page, "A02_wallet_empty")
        bal = page.inner_text("#w-bal")
        print(f"  Balance: {bal} RWF (expected 0)")
        if bal.strip() != "0":
            issues.append(f"Expected balance 0, got {bal!r}")

        # Top-up 10,000
        print("\n[A2] Top up 10,000 RWF ...")
        page.click("#btn-topup-w")
        page.wait_for_selector("#s-topup.active", timeout=3000)
        page.click(".preset:nth-child(2)")   # 10,000
        page.click("#btn-pay")
        page.wait_for_selector("#s-topup-wait.active", timeout=5000)
        shot(page, "A03_waiting")

        # SimulatedProvider auto-approves -> set-PIN screen
        page.wait_for_selector("#s-pin-set.active", timeout=15000)
        shot(page, "A04_pin_set")
        title = page.inner_text("#ps-title")
        print(f"  PIN-set title: {title!r}")
        if "set" not in title.lower() and "pin" not in title.lower():
            issues.append(f"Unexpected PIN-set title: {title!r}")

        # Set PIN using 4-box inputs
        print(f"\n[A3] Set PIN {TEST_PIN} ...")
        fill_pin(page, "ps-n", list(TEST_PIN))
        fill_pin(page, "ps-c", list(TEST_PIN))  # ps-c1..ps-c4
        # auto-submit fires; wallet appears
        page.wait_for_selector("#s-wallet.active", timeout=8000)
        shot(page, "A05_wallet_funded")
        bal = page.inner_text("#w-bal")
        print(f"  Balance: {bal} RWF")
        if "10,000" not in bal:
            issues.append(f"Expected 10,000 balance, got {bal!r}")

        # Start session
        print("\n[A4] Start + stop session ...")
        page.click("#btn-start")
        page.wait_for_selector("#s-session.active", timeout=8000)
        shot(page, "A06_session")
        el0 = page.inner_text("#elapsed")
        time.sleep(3)
        el3 = page.inner_text("#elapsed")
        print(f"  Elapsed: {el0} -> {el3}")
        if el0 == el3:
            issues.append("Elapsed clock not ticking")

        page.click("#btn-stop")
        page.wait_for_selector("#s-receipt.active", timeout=8000)
        shot(page, "A07_receipt")
        print(f"  Receipt: {page.inner_text('#r-title')}")

        # ==============================================================
        # PASS B — returning guest (correct PIN)
        # ==============================================================
        print("\n" + "="*50 + "\nPASS B — returning guest\n" + "="*50)

        page.goto(f"{BASE}/charge/DOVE-01")
        page.wait_for_selector("#s-charger.active", timeout=5000)
        page.fill("#inp-phone", phone_raw)
        page.click("#btn-check")
        # has PIN + balance -> PIN entry
        page.wait_for_selector("#s-pin-entry.active", timeout=5000)
        shot(page, "B01_pin_entry")
        print("  Arrived at PIN entry screen.")

        # Wrong PIN first
        print("\n[B2] Wrong PIN ...")
        fill_pin(page, "pe-", ["0","0","0","0"])
        page.wait_for_selector("#pe-hint:not(:empty)", timeout=5000)
        hint = page.inner_text("#pe-hint")
        print(f"  Hint: {hint!r}")
        if "wrong" not in hint.lower() and "attempt" not in hint.lower():
            issues.append(f"Expected attempt hint, got {hint!r}")
        shot(page, "B02_wrong_pin")

        # Correct PIN
        print(f"\n[B3] Correct PIN {TEST_PIN} ...")
        fill_pin(page, "pe-", list(TEST_PIN))
        page.wait_for_selector("#s-wallet.active", timeout=5000)
        shot(page, "B03_wallet_unlocked")
        bal = page.inner_text("#w-bal")
        print(f"  Balance: {bal} RWF")

        # Quick session
        page.click("#btn-start")
        page.wait_for_selector("#s-session.active", timeout=8000)
        page.click("#btn-stop")
        page.wait_for_selector("#s-receipt.active", timeout=8000)
        shot(page, "B04_receipt")

        # ==============================================================
        # PASS C — lockout (3 wrong -> locked -> top-up -> unlock)
        # ==============================================================
        print("\n" + "="*50 + "\nPASS C — 3-strike lockout\n" + "="*50)

        page.goto(f"{BASE}/charge/DOVE-01")
        page.wait_for_selector("#s-charger.active", timeout=5000)
        page.fill("#inp-phone", phone_raw)
        page.click("#btn-check")
        page.wait_for_selector("#s-pin-entry.active", timeout=5000)

        print("\n[C1] Wrong PIN x3 to trigger lockout ...")
        for attempt in range(1, 4):
            fill_pin(page, "pe-", ["9","9","9","9"])
            time.sleep(1.5)  # wait for API response
            current = page.query_selector("#s-pin-locked.active")
            if current:
                print(f"  Locked after {attempt} attempt(s).")
                break
            hint = page.inner_text("#pe-hint")
            print(f"  Attempt {attempt}: {hint!r}")

        page.wait_for_selector("#s-pin-locked.active", timeout=5000)
        shot(page, "C01_locked")
        print("  Locked screen shown.")

        # Also verify GET /api/wallet reflects locked state
        r = urllib.request.urlopen(
            f"{BASE}/api/wallet/{urllib.parse.quote(normPhone(phone_raw))}", timeout=3)
        wallet = json.loads(r.read())
        if not wallet.get("pin_locked"):
            issues.append("API: pin_locked not True after lockout")
        else:
            print("  API confirms pin_locked=true.")

        # Top up to unlock
        print("\n[C2] Top up to unlock ...")
        page.click("button.btn-lk")   # "Top up to unlock" button
        page.wait_for_selector("#s-topup.active", timeout=3000)
        page.fill("#inp-amount", "5000")
        page.click("#btn-pay")
        page.wait_for_selector("#s-topup-wait.active", timeout=5000)
        page.wait_for_selector("#s-pin-set.active", timeout=15000)
        shot(page, "C02_pin_reset")
        title = page.inner_text("#ps-title")
        print(f"  PIN-reset title: {title!r}")

        NEW_PIN = "7777"
        fill_pin(page, "ps-n", list(NEW_PIN))
        fill_pin(page, "ps-c", list(NEW_PIN))  # ps-c1..ps-c4
        page.wait_for_selector("#s-wallet.active", timeout=8000)
        shot(page, "C03_wallet_after_reset")
        print(f"  New PIN {NEW_PIN} set. Balance: {page.inner_text('#w-bal')} RWF")

        # Verify new PIN works and account is unlocked
        print(f"\n[C3] Verify new PIN {NEW_PIN} ...")
        page.goto(f"{BASE}/charge/DOVE-01")
        page.wait_for_selector("#s-charger.active", timeout=5000)
        page.fill("#inp-phone", phone_raw)
        page.click("#btn-check")
        page.wait_for_selector("#s-pin-entry.active", timeout=5000)
        fill_pin(page, "pe-", list(NEW_PIN))
        page.wait_for_selector("#s-wallet.active", timeout=5000)
        print(f"  Unlocked. Balance: {page.inner_text('#w-bal')} RWF")
        shot(page, "C04_unlocked")

        # Console errors
        print("\n[end] Console errors ...")
        errs = []
        page.on("console", lambda m: errs.append(m) if m.type == "error" else None)
        page.wait_for_timeout(400)
        if errs:
            issues.append(f"Console errors: {[m.text for m in errs]}")
        else:
            print("  None.")

        browser.close()

    print("\n" + "="*50)
    if issues:
        print(f"ISSUES ({len(issues)}):")
        for i in issues: print(f"  * {i}")
        sys.exit(1)
    else:
        print("ALL CHECKS PASSED.")
    print(f"Screenshots: {SCREENSHOTS}")


# helper for API call in Pass C
import urllib.parse
def normPhone(raw):
    p = raw.replace(" ","")
    if p.startswith("0"): p = "+250" + p[1:]
    return p


if __name__ == "__main__":
    run()
