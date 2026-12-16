-- Migration: dedupe revealed_cards and enforce one row per card per hand
-- (block52/indexer#32).
--
-- checkAndHandleShowdown ran once per show/muck/fold action in a showdown
-- block, and each run re-inserted the hand's full board and shown hole cards.
-- The ON CONFLICT DO NOTHING on those inserts was a silent no-op because
-- revealed_cards had no unique constraint, so ~30% of rows were duplicates
-- and the fairness chi-squared failed on inflated, correlated counts.
--
-- Idempotent: safe to run more than once, and a no-op on a healthy database.
--
-- Upgrading an existing database:
--   psql ... -f sql/13-dedupe-revealed-cards.sql
--   psql ... -f sql/init.sql            -- idempotent: picks up the unique index
--
-- No re-indexing needed: duplicates are removed in place and the aggregates
-- are recomputed from what remains.

-- 1. One physical card can only be dealt once per hand, board or hole, so
--    (game_id, hand_number, card) is the natural key. Keep the oldest row.
DELETE FROM revealed_cards a
USING revealed_cards b
WHERE a.id > b.id
  AND a.game_id = b.game_id
  AND a.hand_number = b.hand_number
  AND a.card = b.card;

-- 2. The unique index makes the existing ON CONFLICT DO NOTHING inserts
--    actually skip repeats (ON CONFLICT never fires without a unique index).
CREATE UNIQUE INDEX IF NOT EXISTS uq_revealed_cards_hand_card
    ON revealed_cards (game_id, hand_number, card);

-- 3. Recompute the aggregate counts from the deduplicated rows. Zero first so
--    cards that lost all their rows (none expected) don't keep stale counts.
UPDATE card_distribution_stats
SET total_appearances = 0, community_appearances = 0, hole_card_appearances = 0, last_updated = NOW();
SELECT update_card_distribution_stats();
