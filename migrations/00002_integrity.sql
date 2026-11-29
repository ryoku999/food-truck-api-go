-- +goose Up
ALTER TABLE payments ADD CONSTRAINT payments_cash_change_check CHECK (
  ("receivedAmount" IS NULL AND "changeAmount" IS NULL) OR
  ("receivedAmount" IS NOT NULL AND "changeAmount" IS NOT NULL AND "changeAmount" >= 0 AND "receivedAmount" = amount + "changeAmount")
);
ALTER TABLE bill_parts ADD CONSTRAINT bill_parts_nonnegative_total CHECK (total >= 0);
ALTER TABLE bill_part_items ADD CONSTRAINT bill_part_items_quantity_positive CHECK (quantity > 0);
ALTER TABLE bill_part_items ADD CONSTRAINT bill_part_items_amount_nonnegative CHECK (amount >= 0);
CREATE UNIQUE INDEX cash_register_one_open_session ON cash_register_sessions ("cashRegisterId") WHERE status = 'OPEN';
ALTER TABLE refresh_tokens ALTER COLUMN id SET DEFAULT uuidv7();

-- +goose Down
ALTER TABLE refresh_tokens ALTER COLUMN id SET DEFAULT gen_random_uuid();
DROP INDEX cash_register_one_open_session;
ALTER TABLE bill_part_items DROP CONSTRAINT bill_part_items_amount_nonnegative;
ALTER TABLE bill_part_items DROP CONSTRAINT bill_part_items_quantity_positive;
ALTER TABLE bill_parts DROP CONSTRAINT bill_parts_nonnegative_total;
ALTER TABLE payments DROP CONSTRAINT payments_cash_change_check;
