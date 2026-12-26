-- Migration: derive sessions for tournament-directed tables (indexer#35).
--
-- player_sessions rows were only written on player_joined_game /
-- player_left_game events, and the chain emits those only in the MsgJoinGame
-- handler. Tournament players are seated, moved and busted by the tournament
-- director with no MsgJoinGame, so tournament play produced no sessions at
-- all and "last session" went weeks stale while players were at a table.
--
-- Fix: synthesize sessions from hand_players (which is written for every
-- finished hand, directed tables included). A derived session is a player's
-- presence at one table: it opens at their first hand there and closes at
-- their last once the table has moved on without them; while they were in
-- the table's latest hand it stays open. Event-recorded sessions remain
-- authoritative: a (player, game) that has any 'event' row is never derived.
--
-- Money: derived rows carry buy_in/cash_out 0 — tournament entries and
-- payouts are tournament-level, not table-level, and are tracked by the
-- money events. Aggregates built over session money are therefore unchanged.
--
-- The function is rerun after every indexing cycle (refreshPlayerStats) and
-- rebuilds all derived rows from scratch; 'event' rows are never touched.
--
-- Idempotent: safe to run more than once. The SELECT at the end is the
-- backfill — historical tournament sessions appear immediately.

ALTER TABLE player_sessions ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'event';

CREATE OR REPLACE FUNCTION sync_derived_sessions()
RETURNS void AS $$
BEGIN
    DELETE FROM player_sessions WHERE source = 'derived';

    INSERT INTO player_sessions
        (player_address, game_id, join_block, leave_block, buy_in_amount, cash_out_amount, hands_played, source)
    SELECT
        hp.player_address,
        hp.game_id,
        min(hp.block_height),
        -- Open (NULL) while the player was in the table's latest hand;
        -- closed at their last hand once the table moved on without them.
        CASE WHEN max(hp.block_height) < tbl.last_block THEN max(hp.block_height) END,
        0, 0,
        count(*),
        'derived'
    FROM hand_players hp
    JOIN (
        SELECT game_id, max(block_height) AS last_block
        FROM hand_players
        GROUP BY game_id
    ) tbl USING (game_id)
    WHERE NOT EXISTS (
        SELECT 1 FROM player_sessions s
        WHERE s.source = 'event'
          AND s.player_address = hp.player_address
          AND s.game_id = hp.game_id
    )
    GROUP BY hp.player_address, hp.game_id, tbl.last_block
    ON CONFLICT (player_address, game_id, join_block) DO NOTHING;
END;
$$ LANGUAGE plpgsql;

SELECT sync_derived_sessions();
