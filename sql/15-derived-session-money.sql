-- Migration: real tournament money on derived sessions (indexer#35 follow-up).
--
-- Derived table sessions (sql/14) carried buy_in/cash_out 0. The amounts
-- exist in tournament_entries (registered/unregistered/finished events):
-- gross buy_in, refund, payout per (tournament, player). This wires them in:
--
--   - A table session's tournament is games.tournament_id when the
--     tournament_table_created event was indexed, else derived from the
--     directed-table naming convention: <tournament_id>-t<N>.
--   - The player's tournament net lands once, not once per table: the gross
--     buy-in (minus any refund) on their FIRST table session of that
--     tournament, the payout on their LAST. A single-table run carries both.
--   - Sums cover re-entries (one tournament_entries row per registration).
--
-- Replaces sync_derived_sessions() wholesale; the Go side calls it unchanged
-- after every indexing cycle. Idempotent; the trailing SELECT re-derives
-- everything with money immediately.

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

    -- Tournament money: buy-in on the first table session, payout on the last.
    WITH linked AS (
        SELECT ps.id, ps.player_address,
               COALESCE(g.tournament_id, regexp_replace(ps.game_id, '-t[0-9]+$', '')) AS tournament_id,
               row_number() OVER (PARTITION BY ps.player_address,
                                               COALESCE(g.tournament_id, regexp_replace(ps.game_id, '-t[0-9]+$', ''))
                                  ORDER BY ps.join_block)      AS rn_first,
               row_number() OVER (PARTITION BY ps.player_address,
                                               COALESCE(g.tournament_id, regexp_replace(ps.game_id, '-t[0-9]+$', ''))
                                  ORDER BY ps.join_block DESC) AS rn_last
        FROM player_sessions ps
        LEFT JOIN games g ON g.game_id = ps.game_id
        WHERE ps.source = 'derived'
          AND (g.tournament_id IS NOT NULL OR ps.game_id ~ '-t[0-9]+$')
    ),
    money AS (
        SELECT player_address, tournament_id,
               sum(buy_in) - sum(COALESCE(refund, 0)) AS total_buy_in,
               sum(COALESCE(payout, 0))               AS total_payout
        FROM tournament_entries
        GROUP BY player_address, tournament_id
    )
    UPDATE player_sessions ps
    SET buy_in_amount   = CASE WHEN l.rn_first = 1 THEN m.total_buy_in  ELSE 0 END,
        cash_out_amount = CASE WHEN l.rn_last  = 1 THEN m.total_payout ELSE 0 END
    FROM linked l
    JOIN money m ON m.player_address = l.player_address AND m.tournament_id = l.tournament_id
    WHERE ps.id = l.id;
END;
$$ LANGUAGE plpgsql;

SELECT sync_derived_sessions();
