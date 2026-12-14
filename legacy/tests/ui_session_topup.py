"""
Focused test: top-up while a charging session is active.

Verifies:
  - Session screen shows Energy, Spent (RWF), Wallet balance
  - Top up button is present on session screen
  - After mid-session top-up (guest already has PIN): returns straight to
    session with updated balance — no PIN prompt
  - Session polling resumes, elapsed clock still ticks

Run with:
    .venv/Scripts/python tests/ui_session_topup.py
"""

import json
import os
import random
import sys
import time
import urllib.parse
import urllib.request

from playwright.sync_api import sync_playwright

BASE       = "http://127.0.0.1:8000"
SCREENSHOTS= os.path.join(os.path.dirname(__file__), "screenshots")
os.makedirs(SCREENSHOTS, exist_ok=True)


def shot(page, name):
    path = os.path.join(SCREENSHOTS, f"ST_{name}.png")
    page.screenshot(path=path, full_page=True)
    print(f"  [screenshot] ST_{name}.png")


def fill_pin(page, prefix, digits):
    for i, d in enumerate(digits, 1):
        page.fill(f"#{prefix}{i}", d)
        time.sleep(0.06)


def stop_stale(phone_norm):
    try:
        for sid in range(1, 60):
            try:
                r = urllib.request.urlopen(f"{BASE}/api/sessions/{sid}", timeout=2)
                s = json.loads(r.read())
                if s.get("state") == "active" and s.get("charger_code") == "DOVE-01":
                    urllib.request.urlopen(
                        urllib.request.Request(
                            f"{BASE}/api/sessions/{sid}/stop", method="POST"),
                        timeout=3)
                    print(f"  [setup] stopped session #{sid}")
                    break
            except Exception:
                pass
    except Exception:
        pass


def run():
    issues = []
    phone_raw = f"07{random.randint(10000000,99999999)}"
    phone_norm = "+250" + phone_raw[1:]
    PIN = "5566"
    print(f"[setup] phone={phone_raw}")
    stop_stale(phone_norm)

    with sync_playwright() as p:
        browser = p.chromium.launch(headless=False, args=["--window-size=420,850"])
        ctx  = browser.new_context(viewport={"width":420,"height":850}, device_scale_factor=2)
        page = ctx.new_page()

        # ── Step 1: new guest, top up, set PIN, arrive at wallet ──────────
        print("\n[1] New guest, top up and set PIN ...")
        page.goto(f"{BASE}/charge/DOVE-01")
        page.wait_for_selector("#s-charger.active", timeout=5000)
        page.fill("#inp-phone", phone_raw)
        page.click("#btn-check")
        page.wait_for_selector("#s-wallet.active", timeout=5000)

        page.click("#btn-topup-w")
        page.wait_for_selector("#s-topup.active", timeout=3000)
        page.click(".preset:nth-child(2)")   # 10,000
        page.click("#btn-pay")
        page.wait_for_selector("#s-pin-set.active", timeout=15000)

        fill_pin(page, "ps-n", list(PIN))
        fill_pin(page, "ps-c", list(PIN))
        page.wait_for_selector("#s-wallet.active", timeout=8000)
        bal_before = page.inner_text("#w-bal").replace(",","")
        print(f"  Balance before session: {bal_before} RWF")

        # ── Step 2: start session ─────────────────────────────────────────
        print("\n[2] Start session ...")
        page.click("#btn-start")
        page.wait_for_selector("#s-session.active", timeout=8000)
        shot(page, "01_session_start")

        # Verify session screen elements (tiles now use icons, not text labels)
        energy_sub = page.inner_text("#s-session .tiles .tile:nth-child(1) .sub")
        cost_sub   = page.inner_text("#s-session .tiles .tile:nth-child(2) .sub")
        bal_shown  = page.inner_text("#se-bal")
        topup_btn  = page.is_visible("#btn-topup-session")
        print(f"  Tile sub-labels: '{energy_sub}' | '{cost_sub}'")
        print(f"  Balance shown: {bal_shown} RWF")
        print(f"  Top up button visible: {topup_btn}")

        if "kwh" not in energy_sub.lower():
            issues.append(f"Expected kWh in energy sub-label, got {energy_sub!r}")
        if "rwf" not in cost_sub.lower():
            issues.append(f"Expected RWF in cost sub-label, got {cost_sub!r}")
        if not topup_btn:
            issues.append("Top up button not visible on session screen")
        if "—" in bal_shown or bal_shown.strip() == "":
            issues.append(f"Balance not shown on session screen: {bal_shown!r}")

        # Let 3 s pass so elapsed ticks
        time.sleep(3)
        el = page.inner_text("#elapsed")
        print(f"  Elapsed after 3 s: {el}")
        if el == "00:00:00":
            issues.append("Elapsed clock not ticking")

        # ── Step 3: top up mid-session ────────────────────────────────────
        print("\n[3] Top up while session is active ...")
        page.click("#btn-topup-session")
        page.wait_for_selector("#s-topup.active", timeout=3000)
        shot(page, "02_topup_form_mid_session")

        page.click(".preset:nth-child(1)")   # 5,000
        page.click("#btn-pay")
        page.wait_for_selector("#s-topup-wait.active", timeout=5000)
        shot(page, "03_topup_waiting")

        # Simulated provider auto-approves. Guest already has a PIN,
        # so we should go STRAIGHT back to session — no PIN-set screen.
        page.wait_for_selector("#s-session.active", timeout=15000)
        shot(page, "04_session_after_topup")
        print("  Returned to session screen (no PIN prompt) - correct!")

        bal_after_topup = page.inner_text("#se-bal")
        print(f"  Balance after top-up: {bal_after_topup} RWF")

        # Balance should have increased (was ~10,000, added 5,000)
        bal_num = int(bal_after_topup.replace(",",""))
        if bal_num <= int(bal_before):
            issues.append(
                f"Balance did not increase after mid-session top-up: "
                f"before={bal_before}, after={bal_after_topup}")

        # Session polling should have resumed — elapsed keeps ticking
        el_before = page.inner_text("#elapsed")
        time.sleep(2)
        el_after  = page.inner_text("#elapsed")
        print(f"  Elapsed: {el_before} -> {el_after}")
        if el_before == el_after:
            issues.append("Elapsed clock stopped after mid-session top-up")

        # ── Step 4: stop session ──────────────────────────────────────────
        print("\n[4] Stop session ...")
        page.click("#btn-stop")
        page.wait_for_selector("#s-receipt.active", timeout=8000)
        shot(page, "05_receipt")
        print(f"  Receipt: {page.inner_text('#r-title')}")

        browser.close()

    print("\n" + "="*48)
    if issues:
        print(f"ISSUES ({len(issues)}):")
        for i in issues: print(f"  * {i}")
        sys.exit(1)
    else:
        print("ALL CHECKS PASSED.")


if __name__ == "__main__":
    run()
