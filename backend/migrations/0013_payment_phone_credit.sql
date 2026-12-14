-- 0013_payment_phone_credit: what a top-up needs that 0001 left out.
--
-- phone: the E.164 number the collection was sent to (personal data). The
-- reconciler re-submits an ambiguous request with the same body, the
-- idempotency check compares it, and the customer sees it masked. NULL only
-- for rows written before this migration (there are none in production).
--
-- credited_amount: what the wallet was credited on the first transition to
-- successful: min(reported, requested), so never more than was asked for.

-- +goose Up
ALTER TABLE payments
    ADD COLUMN phone text CONSTRAINT payments_phone_e164 CHECK (phone ~ '^\+[1-9][0-9]{6,14}$'),
    ADD COLUMN credited_amount bigint
        CONSTRAINT payments_credited_amount_bounds CHECK (credited_amount > 0 AND credited_amount <= amount);

-- +goose Down
ALTER TABLE payments DROP COLUMN credited_amount, DROP COLUMN phone;
