-- Poker Hands Indexer Schema
-- For tracking card distribution and proving randomness
--
-- Privacy: only cards SHOWN at the table are stored: community cards, and the
-- hole cards of players whose status was "showing" in the chain's masked public
-- game state when the hand ended. Decks are never stored.
--
-- Randomness analysis (frequency views, chi-squared) uses COMMUNITY cards only:
-- they are an unbiased sample of deck positions. Shown hole cards are a biased
-- sample (only hands that reached showdown), so they're counted in
-- hole_card_appearances but excluded from the randomness tests.
--
-- This file is idempotent (IF NOT EXISTS / OR REPLACE), so it can be re-applied
-- to upgrade an existing database.

-- Extension for statistical functions
CREATE EXTENSION IF NOT EXISTS tablefunc;

-- ============================================
-- Core Tables
-- ============================================

-- Track each hand that was started
CREATE TABLE IF NOT EXISTS poker_hands (
    id SERIAL PRIMARY KEY,
    game_id TEXT NOT NULL,
    hand_number INTEGER NOT NULL,
    block_height BIGINT NOT NULL,
    deck_seed TEXT NOT NULL, -- the block hash used as the shuffle seed (public)
    tx_hash TEXT,
    indexed_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),

    -- Ensure uniqueness per game/hand combination
    UNIQUE(game_id, hand_number)
);

-- Track completed hands with revealed cards
CREATE TABLE IF NOT EXISTS hand_results (
    id SERIAL PRIMARY KEY,
    game_id TEXT NOT NULL,
    hand_number INTEGER NOT NULL,
    block_height BIGINT NOT NULL,
    community_cards TEXT[] NOT NULL DEFAULT '{}',
    winner_count INTEGER NOT NULL DEFAULT 0,
    tx_hash TEXT,
    indexed_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),

    UNIQUE(game_id, hand_number)
);

-- Track individual revealed cards for distribution analysis
CREATE TABLE IF NOT EXISTS revealed_cards (
    id SERIAL PRIMARY KEY,
    game_id TEXT NOT NULL,
    hand_number INTEGER NOT NULL,
    block_height BIGINT NOT NULL,
    card TEXT NOT NULL,
    card_type TEXT NOT NULL, -- 'hole' or 'community'
    position INTEGER, -- position in sequence (0-4 for community, seat for hole cards)
    indexed_at TIMESTAMP WITH TIME ZONE DEFAULT NOW()
);

-- Aggregate card distribution statistics (materialized for performance)
CREATE TABLE IF NOT EXISTS card_distribution_stats (
    id SERIAL PRIMARY KEY,
    card TEXT NOT NULL UNIQUE,
    rank CHAR(1) NOT NULL,      -- '2'-'9', 'T', 'J', 'Q', 'K', 'A'
    suit CHAR(1) NOT NULL,      -- 'h', 'd', 'c', 's'
    total_appearances INTEGER NOT NULL DEFAULT 0,
    community_appearances INTEGER NOT NULL DEFAULT 0,
    hole_card_appearances INTEGER NOT NULL DEFAULT 0,
    last_updated TIMESTAMP WITH TIME ZONE DEFAULT NOW()
);

-- Initialize card distribution stats with all 52 cards
INSERT INTO card_distribution_stats (card, rank, suit, total_appearances, community_appearances, hole_card_appearances)
SELECT
    rank || suit as card,
    rank,
    suit,
    0, 0, 0
FROM
    (VALUES ('2'),('3'),('4'),('5'),('6'),('7'),('8'),('9'),('T'),('J'),('Q'),('K'),('A')) AS ranks(rank),
    (VALUES ('h'),('d'),('c'),('s')) AS suits(suit)
ON CONFLICT (card) DO NOTHING;

-- ============================================
-- Indexes for Query Performance
-- ============================================

CREATE INDEX IF NOT EXISTS idx_poker_hands_game_id ON poker_hands(game_id);
CREATE INDEX IF NOT EXISTS idx_poker_hands_block_height ON poker_hands(block_height);
CREATE INDEX IF NOT EXISTS idx_poker_hands_deck_seed ON poker_hands(deck_seed);

CREATE INDEX IF NOT EXISTS idx_hand_results_game_id ON hand_results(game_id);
CREATE INDEX IF NOT EXISTS idx_hand_results_block_height ON hand_results(block_height);

CREATE INDEX IF NOT EXISTS idx_revealed_cards_card ON revealed_cards(card);
CREATE INDEX IF NOT EXISTS idx_revealed_cards_game_hand ON revealed_cards(game_id, hand_number);
CREATE INDEX IF NOT EXISTS idx_revealed_cards_block_height ON revealed_cards(block_height);

-- One physical card is dealt at most once per hand, board or hole. The unique
-- index is what makes the indexer's ON CONFLICT DO NOTHING inserts skip
-- repeats (indexer#32). The DELETE self-heals a database that was written
-- before the index existed, so this file stays safe to re-apply; it is a
-- no-op on a healthy database (full cleanup: sql/13-dedupe-revealed-cards.sql).
DELETE FROM revealed_cards a
USING revealed_cards b
WHERE a.id > b.id
  AND a.game_id = b.game_id
  AND a.hand_number = b.hand_number
  AND a.card = b.card;
CREATE UNIQUE INDEX IF NOT EXISTS uq_revealed_cards_hand_card
    ON revealed_cards (game_id, hand_number, card);

-- ============================================
-- Views for Analysis
-- ============================================

-- View: Card frequency with expected vs actual
CREATE OR REPLACE VIEW card_frequency_analysis AS
SELECT
    cds.card,
    cds.rank,
    cds.suit,
    cds.community_appearances AS total_appearances,
    (SELECT COUNT(*) FROM revealed_cards WHERE card_type = 'community') as total_cards_dealt,
    CASE
        WHEN (SELECT COUNT(*) FROM revealed_cards WHERE card_type = 'community') > 0
        THEN ROUND(cds.community_appearances::NUMERIC / (SELECT COUNT(*) FROM revealed_cards WHERE card_type = 'community') * 100, 4)
        ELSE 0
    END as actual_percentage,
    ROUND(100.0 / 52, 4) as expected_percentage,
    CASE
        WHEN (SELECT COUNT(*) FROM revealed_cards WHERE card_type = 'community') > 0
        THEN ROUND(
            (cds.community_appearances::NUMERIC / (SELECT COUNT(*) FROM revealed_cards WHERE card_type = 'community') - 1.0/52) * 100,
            4
        )
        ELSE 0
    END as deviation_percentage
FROM card_distribution_stats cds
ORDER BY cds.community_appearances DESC;

-- View: Rank distribution (aggregated by rank)
CREATE OR REPLACE VIEW rank_distribution AS
SELECT
    cds.rank,
    SUM(cds.community_appearances) as total_appearances,
    CASE
        WHEN (SELECT COUNT(*) FROM revealed_cards WHERE card_type = 'community') > 0
        THEN ROUND(SUM(cds.community_appearances)::NUMERIC / (SELECT COUNT(*) FROM revealed_cards WHERE card_type = 'community') * 100, 4)
        ELSE 0
    END as actual_percentage,
    ROUND(100.0 / 13, 4) as expected_percentage
FROM card_distribution_stats cds
GROUP BY cds.rank
ORDER BY
    CASE cds.rank
        WHEN 'A' THEN 14
        WHEN 'K' THEN 13
        WHEN 'Q' THEN 12
        WHEN 'J' THEN 11
        WHEN 'T' THEN 10
        ELSE cds.rank::INTEGER
    END DESC;

-- View: Suit distribution (aggregated by suit)
CREATE OR REPLACE VIEW suit_distribution AS
SELECT
    cds.suit,
    CASE cds.suit
        WHEN 'h' THEN 'Hearts'
        WHEN 'd' THEN 'Diamonds'
        WHEN 'c' THEN 'Clubs'
        WHEN 's' THEN 'Spades'
    END as suit_name,
    SUM(cds.community_appearances) as total_appearances,
    CASE
        WHEN (SELECT COUNT(*) FROM revealed_cards WHERE card_type = 'community') > 0
        THEN ROUND(SUM(cds.community_appearances)::NUMERIC / (SELECT COUNT(*) FROM revealed_cards WHERE card_type = 'community') * 100, 4)
        ELSE 0
    END as actual_percentage,
    ROUND(100.0 / 4, 4) as expected_percentage
FROM card_distribution_stats cds
GROUP BY cds.suit
ORDER BY SUM(cds.community_appearances) DESC;

-- View: Deck seed entropy analysis
CREATE OR REPLACE VIEW seed_entropy_analysis AS
SELECT
    deck_seed,
    COUNT(*) as times_used,
    MIN(block_height) as first_block,
    MAX(block_height) as last_block,
    ARRAY_AGG(DISTINCT game_id) as games
FROM poker_hands
GROUP BY deck_seed
HAVING COUNT(*) > 1
ORDER BY COUNT(*) DESC;

-- ============================================
-- Functions
-- ============================================

-- Function to update card distribution stats from revealed_cards
CREATE OR REPLACE FUNCTION update_card_distribution_stats()
RETURNS void AS $$
BEGIN
    UPDATE card_distribution_stats cds
    SET
        total_appearances = subq.total,
        community_appearances = subq.community,
        hole_card_appearances = subq.hole,
        last_updated = NOW()
    FROM (
        SELECT
            card,
            COUNT(*) as total,
            COUNT(*) FILTER (WHERE card_type = 'community') as community,
            COUNT(*) FILTER (WHERE card_type = 'hole') as hole
        FROM revealed_cards
        GROUP BY card
    ) subq
    WHERE cds.card = subq.card;
END;
$$ LANGUAGE plpgsql;

-- Function to calculate chi-squared statistic for randomness test
-- Returns columns matching Go ChiSquaredResult struct
CREATE OR REPLACE FUNCTION calculate_chi_squared()
RETURNS TABLE(
    chi_squared NUMERIC,
    degrees_of_freedom INTEGER,
    p_value NUMERIC,
    result TEXT,
    interpretation TEXT
) AS $$
DECLARE
    total_cards BIGINT;
    expected_per_card NUMERIC;
    chi_sq_value NUMERIC;
BEGIN
    SELECT COUNT(*) INTO total_cards FROM revealed_cards WHERE card_type = 'community';

    IF total_cards = 0 THEN
        RETURN QUERY SELECT
            0::NUMERIC,
            51,
            0::NUMERIC,
            'NO_DATA'::TEXT,
            'No card data available for analysis'::TEXT;
        RETURN;
    END IF;

    expected_per_card := total_cards::NUMERIC / 52;

    -- Calculate chi-squared value
    SELECT SUM(POWER(community_appearances - expected_per_card, 2) / expected_per_card)
    INTO chi_sq_value
    FROM card_distribution_stats;

    -- Chi-squared for individual cards (51 degrees of freedom)
    -- Critical values: df=51, p=0.05: 68.67, p=0.01: 76.15
    RETURN QUERY
    SELECT
        chi_sq_value,
        51,
        -- Approximate p-value based on critical values
        CASE
            WHEN chi_sq_value < 68.67 THEN 0.10  -- p > 0.05, roughly estimate as 0.10
            WHEN chi_sq_value < 76.15 THEN 0.03  -- 0.01 < p < 0.05, estimate as 0.03
            ELSE 0.005  -- p < 0.01, estimate as 0.005
        END::NUMERIC,
        CASE
            WHEN chi_sq_value < 68.67 THEN 'PASS'
            WHEN chi_sq_value < 76.15 THEN 'MARGINAL'
            ELSE 'FAIL'
        END::TEXT,
        CASE
            WHEN chi_sq_value < 68.67 THEN 'Card distribution is consistent with random shuffling (p > 0.05)'
            WHEN chi_sq_value < 76.15 THEN 'Card distribution shows slight deviation from expected (0.01 < p < 0.05)'
            ELSE 'Card distribution shows significant deviation from expected (p < 0.01) - Non-random distribution detected'
        END::TEXT;
END;
$$ LANGUAGE plpgsql;

-- Trigger to auto-update stats when cards are inserted
CREATE OR REPLACE FUNCTION trigger_update_card_stats()
RETURNS TRIGGER AS $$
BEGIN
    UPDATE card_distribution_stats
    SET
        total_appearances = total_appearances + 1,
        community_appearances = community_appearances + CASE WHEN NEW.card_type = 'community' THEN 1 ELSE 0 END,
        hole_card_appearances = hole_card_appearances + CASE WHEN NEW.card_type = 'hole' THEN 1 ELSE 0 END,
        last_updated = NOW()
    WHERE card = NEW.card;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE TRIGGER after_card_insert
AFTER INSERT ON revealed_cards
FOR EACH ROW
EXECUTE FUNCTION trigger_update_card_stats();
