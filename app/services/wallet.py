"""
Enebula EV Charging Platform — Wallet Service
==============================================

Every change to a guest's money goes through this file. Nothing else in the
system should ever modify Guest.wallet_balance directly.

Two guarantees, every single time:
  1. The guest's balance and the WalletTransaction ledger always agree.
  2. A wallet can never go negative.

The ledger (WalletTransaction) is append-only: one row per money movement,
never edited or deleted. The sum of a guest's ledger rows always equals
their wallet_balance.

All amounts are whole RWF.
"""

from sqlalchemy.orm import Session as DbSession

from app.models import Guest, WalletTransaction, TxnType


class InsufficientFunds(Exception):
    """Raised when a deduction would push a wallet below zero."""
    pass


def _apply(db: DbSession, guest: Guest, txn_type: TxnType, amount: int,
           note: str = "", session_id: int | None = None,
           payment_id: int | None = None) -> WalletTransaction:
    """
    Apply a SIGNED amount to a wallet and write one ledger row.
    Positive amount adds money, negative removes it.

    Does NOT check for negative balance — public functions do that first.
    Does NOT commit — the caller controls the transaction boundary, so a
    wallet change and a session update can be committed atomically together.
    """
    guest.wallet_balance = guest.wallet_balance + amount

    txn = WalletTransaction(
        guest_id=guest.id,
        type=txn_type,
        amount=amount,
        balance_after=guest.wallet_balance,
        note=note,
        session_id=session_id,
        payment_id=payment_id,
    )
    db.add(txn)
    db.flush()
    return txn


def get_balance(guest: Guest) -> int:
    """Return a guest's current wallet balance in RWF."""
    return guest.wallet_balance


def deposit(db: DbSession, guest: Guest, amount: int, note: str = "",
            payment_id: int | None = None) -> WalletTransaction:
    """Add money to a wallet (after a successful top-up). amount > 0."""
    if amount <= 0:
        raise ValueError(f"Deposit amount must be positive, got {amount}.")
    return _apply(db, guest, TxnType.DEPOSIT, amount,
                  note=note or f"Deposit of {amount} RWF",
                  payment_id=payment_id)


def deduct(db: DbSession, guest: Guest, amount: int, note: str = "",
           session_id: int | None = None) -> WalletTransaction:
    """
    Remove money from a wallet. amount > 0.
    Raises InsufficientFunds if the wallet does not hold enough — use this
    when the full amount must succeed or fail as a whole.
    """
    if amount <= 0:
        raise ValueError(f"Deduction amount must be positive, got {amount}.")
    if amount > guest.wallet_balance:
        raise InsufficientFunds(
            f"Wallet has {guest.wallet_balance} RWF, "
            f"cannot deduct {amount} RWF.")
    return _apply(db, guest, TxnType.CHARGE, -amount,
                  note=note or f"Charge of {amount} RWF",
                  session_id=session_id)


def deduct_available(db: DbSession, guest: Guest, amount: int,
                     note: str = "", session_id: int | None = None
                     ) -> tuple[int, WalletTransaction | None]:
    """
    Deduct up to `amount` RWF, but never more than the wallet holds.
    This is what the metering loop uses: it can drain a wallet to exactly
    zero and the session logic then stops charging.

    Returns (amount_actually_deducted, ledger_row_or_None).
    If the wallet is already empty, returns (0, None).
    """
    if amount <= 0:
        raise ValueError(f"Deduction amount must be positive, got {amount}.")
    take = min(amount, guest.wallet_balance)
    if take == 0:
        return 0, None
    txn = _apply(db, guest, TxnType.CHARGE, -take,
                 note=note or f"Charge of {take} RWF",
                 session_id=session_id)
    return take, txn


def refund(db: DbSession, guest: Guest, amount: int, note: str = "",
           session_id: int | None = None) -> WalletTransaction:
    """
    Return money to a guest, removing it from their wallet (e.g. paying out
    a leftover balance at checkout). amount > 0 and <= balance.
    """
    if amount <= 0:
        raise ValueError(f"Refund amount must be positive, got {amount}.")
    if amount > guest.wallet_balance:
        raise InsufficientFunds(
            f"Wallet has {guest.wallet_balance} RWF, "
            f"cannot refund {amount} RWF.")
    return _apply(db, guest, TxnType.REFUND, -amount,
                  note=note or f"Refund of {amount} RWF",
                  session_id=session_id)


def adjust(db: DbSession, guest: Guest, amount: int,
           note: str = "") -> WalletTransaction:
    """
    Apply a SIGNED manual adjustment by an operator (e.g. correcting a balance,
    or zeroing leftover balance after a cash refund handled out-of-band).
    Positive adds money, negative removes it. Recorded as an ADJUSTMENT ledger
    entry so it's distinguishable from deposits, charges, and refunds.

    Never lets the wallet go negative. A `note` (the reason) is strongly
    recommended for the audit trail. Does NOT commit.
    """
    if amount == 0:
        raise ValueError("Adjustment amount cannot be zero.")
    if amount < 0 and -amount > guest.wallet_balance:
        raise InsufficientFunds(
            f"Wallet has {guest.wallet_balance} RWF, "
            f"cannot remove {-amount} RWF.")
    return _apply(db, guest, TxnType.ADJUSTMENT, amount,
                  note=note or f"Manual adjustment of {amount:+d} RWF")
