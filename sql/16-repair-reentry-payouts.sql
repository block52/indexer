-- Migration: repair re-entry payouts written to every registration
-- (indexer#38) and re-aggregate after the double-count fixes (#38, #39).
--
-- recordTournamentFinished updated every payout-NULL registration of a
-- player, so a re-entry player's best payout landed on all of their
-- registrations and the summed session cash-out doubled. The Go fix targets
-- one registration per result; this repairs rows the old code wrote: where
-- the same (tournament, player) has the same positive payout and place on
-- more than one registration, the latest registration keeps it and earlier
-- ones are zeroed (their true busted place isn't recoverable from stored
-- data; payout 0 is).
--
-- The #39 fix (session money counted once) lives in the update_player_stats
-- function — re-apply sql/12-player-stats-complete.sql before this file so
-- the refresh below recomputes with it.
--
-- Idempotent: the repair matches only rows exhibiting the bug signature,
-- and the re-syncs rebuild from source tables.

WITH dups AS (
    SELECT id,
           row_number() OVER (
               PARTITION BY tournament_id, player_address, place, payout
               ORDER BY registered_block DESC
           ) AS rn
    FROM tournament_entries
    WHERE payout > 0 AND place IS NOT NULL
)
UPDATE tournament_entries e
SET payout = 0, place = NULL
FROM dups
WHERE e.id = dups.id AND dups.rn > 1;

SELECT sync_derived_sessions();
SELECT refresh_all_player_stats();
