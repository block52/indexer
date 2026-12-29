package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/block52/indexer/internal/models"
	"github.com/lib/pq"
)

const queryTimeout = 30 * time.Second

func getContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), queryTimeout)
}

// GetHands retrieves poker hands with pagination
func (db *DB) GetHands(limit, offset int, gameID string, startBlock, endBlock int64) ([]models.PokerHand, int64, error) {
	ctx, cancel := getContext()
	defer cancel()

	// Build query with optional filters
	query := `SELECT game_id, hand_number, block_height, deck_seed, tx_hash, indexed_at
	          FROM poker_hands WHERE 1=1`
	countQuery := `SELECT COUNT(*) FROM poker_hands WHERE 1=1`
	args := []interface{}{}
	argPos := 1

	if gameID != "" {
		query += fmt.Sprintf(" AND game_id = $%d", argPos)
		countQuery += fmt.Sprintf(" AND game_id = $%d", argPos)
		args = append(args, gameID)
		argPos++
	}
	if startBlock > 0 {
		query += fmt.Sprintf(" AND block_height >= $%d", argPos)
		countQuery += fmt.Sprintf(" AND block_height >= $%d", argPos)
		args = append(args, startBlock)
		argPos++
	}
	if endBlock > 0 {
		query += fmt.Sprintf(" AND block_height <= $%d", argPos)
		countQuery += fmt.Sprintf(" AND block_height <= $%d", argPos)
		args = append(args, endBlock)
		argPos++
	}

	// Get total count
	var total int64
	if err := db.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count hands: %w", err)
	}

	// Get paginated results
	query += fmt.Sprintf(" ORDER BY block_height DESC, hand_number DESC LIMIT $%d OFFSET $%d", argPos, argPos+1)
	args = append(args, limit, offset)

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query hands: %w", err)
	}
	defer rows.Close()

	hands := []models.PokerHand{} // an empty page is [], not null
	for rows.Next() {
		var hand models.PokerHand
		if err := rows.Scan(&hand.GameID, &hand.HandNumber, &hand.BlockHeight, &hand.DeckSeed, &hand.TxHash, &hand.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("failed to scan hand: %w", err)
		}
		hands = append(hands, hand)
	}

	return hands, total, nil
}

// GetHandDetails retrieves detailed information about a specific hand
func (db *DB) GetHandDetails(gameID string, handNumber int) (*models.HandDetails, error) {
	ctx, cancel := getContext()
	defer cancel()

	details := &models.HandDetails{}

	// Get hand info
	err := db.QueryRowContext(ctx, `
		SELECT game_id, hand_number, block_height, deck_seed, tx_hash, indexed_at
		FROM poker_hands
		WHERE game_id = $1 AND hand_number = $2
	`, gameID, handNumber).Scan(
		&details.GameID, &details.HandNumber, &details.BlockHeight,
		&details.DeckSeed, &details.TxHash, &details.CreatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("hand not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get hand: %w", err)
	}

	// Get result if available
	var result models.HandResult
	err = db.QueryRowContext(ctx, `
		SELECT game_id, hand_number, block_height, community_cards, winner_count, tx_hash, indexed_at
		FROM hand_results
		WHERE game_id = $1 AND hand_number = $2
	`, gameID, handNumber).Scan(
		&result.GameID, &result.HandNumber, &result.BlockHeight,
		pq.Array(&result.CommunityCards), &result.WinnerCount, &result.TxHash, &result.CreatedAt,
	)
	if err == nil {
		details.Result = &result
	} else if err != sql.ErrNoRows {
		return nil, fmt.Errorf("failed to get hand result: %w", err)
	}

	// Get revealed cards
	rows, err := db.QueryContext(ctx, `
		SELECT id, game_id, hand_number, block_height, card, card_type, position, indexed_at
		FROM revealed_cards
		WHERE game_id = $1 AND hand_number = $2
		ORDER BY card_type, position
	`, gameID, handNumber)
	if err != nil {
		return nil, fmt.Errorf("failed to query revealed cards: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var card models.RevealedCard
		if err := rows.Scan(&card.ID, &card.GameID, &card.HandNumber, &card.BlockHeight, &card.Card, &card.CardType, &card.Position, &card.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan revealed card: %w", err)
		}
		details.RevealedCards = append(details.RevealedCards, card)
	}

	return details, nil
}

// GetRevealedCards retrieves all revealed cards for a specific hand
func (db *DB) GetRevealedCards(gameID string, handNumber int) ([]models.RevealedCard, error) {
	ctx, cancel := getContext()
	defer cancel()

	rows, err := db.QueryContext(ctx, `
		SELECT id, game_id, hand_number, block_height, card, card_type, position, indexed_at
		FROM revealed_cards
		WHERE game_id = $1 AND hand_number = $2
		ORDER BY card_type DESC, position
	`, gameID, handNumber)
	if err != nil {
		return nil, fmt.Errorf("failed to query revealed cards: %w", err)
	}
	defer rows.Close()

	var cards []models.RevealedCard
	for rows.Next() {
		var card models.RevealedCard
		if err := rows.Scan(&card.ID, &card.GameID, &card.HandNumber, &card.BlockHeight, &card.Card, &card.CardType, &card.Position, &card.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan revealed card: %w", err)
		}
		cards = append(cards, card)
	}

	return cards, nil
}

// GetStatsSummary retrieves overall statistics
func (db *DB) GetStatsSummary() (*models.StatsSummary, error) {
	ctx, cancel := getContext()
	defer cancel()

	summary := &models.StatsSummary{}

	err := db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM poker_hands) as total_hands,
			(SELECT COUNT(*) FROM hand_results) as total_completed_hands,
			(SELECT COUNT(*) FROM revealed_cards) as total_revealed_cards,
			(SELECT COUNT(DISTINCT game_id) FROM poker_hands) as unique_games,
			(SELECT CONCAT(MIN(block_height), '-', MAX(block_height)) FROM poker_hands) as block_range,
			(SELECT MIN(indexed_at) FROM poker_hands) as first_indexed,
			(SELECT MAX(indexed_at) FROM poker_hands) as last_indexed
	`).Scan(
		&summary.TotalHands,
		&summary.TotalCompletedHands,
		&summary.TotalRevealedCards,
		&summary.UniqueGames,
		&summary.BlockHeightRange,
		&summary.FirstIndexedAt,
		&summary.LastIndexedAt,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to get summary: %w", err)
	}

	return summary, nil
}

// GetCardStats retrieves card frequency statistics
func (db *DB) GetCardStats(card string) ([]models.CardStats, error) {
	ctx, cancel := getContext()
	defer cancel()

	query := `SELECT * FROM card_frequency_analysis WHERE 1=1`
	args := []interface{}{}

	if card != "" {
		query += ` AND card = $1`
		args = append(args, card)
	}

	query += ` ORDER BY total_appearances DESC`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query card stats: %w", err)
	}
	defer rows.Close()

	var stats []models.CardStats
	for rows.Next() {
		var stat models.CardStats
		if err := rows.Scan(&stat.Card, &stat.Rank, &stat.Suit, &stat.TotalAppearances, &stat.ExpectedFrequency, &stat.ActualFrequency, &stat.Deviation, &stat.DeviationPercent); err != nil {
			return nil, fmt.Errorf("failed to scan card stat: %w", err)
		}
		stats = append(stats, stat)
	}

	return stats, nil
}

// GetSuitStats retrieves suit distribution statistics
func (db *DB) GetSuitStats() ([]models.SuitStats, error) {
	ctx, cancel := getContext()
	defer cancel()

	rows, err := db.QueryContext(ctx, `SELECT * FROM suit_distribution ORDER BY suit`)
	if err != nil {
		return nil, fmt.Errorf("failed to query suit stats: %w", err)
	}
	defer rows.Close()

	var stats []models.SuitStats
	for rows.Next() {
		var stat models.SuitStats
		if err := rows.Scan(&stat.Suit, &stat.TotalAppearances, &stat.ExpectedFrequency, &stat.ActualFrequency, &stat.Deviation); err != nil {
			return nil, fmt.Errorf("failed to scan suit stat: %w", err)
		}
		stats = append(stats, stat)
	}

	return stats, nil
}

// GetRankStats retrieves rank distribution statistics
func (db *DB) GetRankStats() ([]models.RankStats, error) {
	ctx, cancel := getContext()
	defer cancel()

	rows, err := db.QueryContext(ctx, `SELECT * FROM rank_distribution ORDER BY rank`)
	if err != nil {
		return nil, fmt.Errorf("failed to query rank stats: %w", err)
	}
	defer rows.Close()

	var stats []models.RankStats
	for rows.Next() {
		var stat models.RankStats
		if err := rows.Scan(&stat.Rank, &stat.TotalAppearances, &stat.ExpectedFrequency, &stat.ActualFrequency, &stat.Deviation); err != nil {
			return nil, fmt.Errorf("failed to scan rank stat: %w", err)
		}
		stats = append(stats, stat)
	}

	return stats, nil
}

// GetChiSquaredTest retrieves chi-squared test results
func (db *DB) GetChiSquaredTest() (*models.ChiSquaredResult, error) {
	ctx, cancel := getContext()
	defer cancel()

	result := &models.ChiSquaredResult{}
	err := db.QueryRowContext(ctx, `SELECT * FROM calculate_chi_squared()`).Scan(
		&result.ChiSquared,
		&result.DegreesOfFreedom,
		&result.PValue,
		&result.Result,
		&result.Interpretation,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to get chi-squared test: %w", err)
	}

	return result, nil
}

// GetSuitChiSquaredTest retrieves chi-squared test results for suit distribution
func (db *DB) GetSuitChiSquaredTest() (*models.ChiSquaredResult, error) {
	ctx, cancel := getContext()
	defer cancel()

	result := &models.ChiSquaredResult{}
	err := db.QueryRowContext(ctx, `SELECT * FROM suit_chi_squared()`).Scan(
		&result.ChiSquared,
		&result.DegreesOfFreedom,
		&result.PValue,
		&result.Result,
		&result.Interpretation,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to get suit chi-squared test: %w", err)
	}

	return result, nil
}

// GetRankChiSquaredTest retrieves chi-squared test results for rank distribution
func (db *DB) GetRankChiSquaredTest() (*models.ChiSquaredResult, error) {
	ctx, cancel := getContext()
	defer cancel()

	result := &models.ChiSquaredResult{}
	err := db.QueryRowContext(ctx, `SELECT * FROM rank_chi_squared()`).Scan(
		&result.ChiSquared,
		&result.DegreesOfFreedom,
		&result.PValue,
		&result.Result,
		&result.Interpretation,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to get rank chi-squared test: %w", err)
	}

	return result, nil
}

// GetOutlierCards retrieves cards with significant deviation
func (db *DB) GetOutlierCards(threshold float64) ([]models.CardStats, error) {
	ctx, cancel := getContext()
	defer cancel()

	if threshold <= 0 {
		threshold = 1.0 // Default 1% deviation
	}

	// Explicit columns: the production view has more columns than the model
	// (total_cards_dealt), so SELECT * scans the wrong values positionally.
	rows, err := db.QueryContext(ctx, `
		SELECT card, rank, suit, total_appearances,
		       expected_percentage, actual_percentage,
		       actual_percentage - expected_percentage AS deviation,
		       deviation_percentage
		FROM card_frequency_analysis
		WHERE ABS(deviation_percentage) > $1
		ORDER BY ABS(deviation_percentage) DESC
	`, threshold)
	if err != nil {
		return nil, fmt.Errorf("failed to query outlier cards: %w", err)
	}
	defer rows.Close()

	var stats []models.CardStats
	for rows.Next() {
		var stat models.CardStats
		if err := rows.Scan(&stat.Card, &stat.Rank, &stat.Suit, &stat.TotalAppearances, &stat.ExpectedFrequency, &stat.ActualFrequency, &stat.Deviation, &stat.DeviationPercent); err != nil {
			return nil, fmt.Errorf("failed to scan card stat: %w", err)
		}
		stats = append(stats, stat)
	}

	return stats, nil
}

// GetSeedEntropy retrieves seed entropy analysis
func (db *DB) GetSeedEntropy() (*models.SeedEntropyData, error) {
	ctx, cancel := getContext()
	defer cancel()

	data := &models.SeedEntropyData{}
	err := db.QueryRowContext(ctx, `
		SELECT
			COUNT(*) as total_seeds,
			COUNT(DISTINCT deck_seed) as unique_seeds,
			COUNT(*) - COUNT(DISTINCT deck_seed) as duplicate_count,
			(COUNT(DISTINCT deck_seed)::float / NULLIF(COUNT(*), 0)) * 100 as entropy_score
		FROM poker_hands
		WHERE deck_seed != ''
	`).Scan(&data.TotalSeeds, &data.UniqueSeeds, &data.DuplicateCount, &data.EntropyScore)

	if err != nil {
		return nil, fmt.Errorf("failed to get seed entropy: %w", err)
	}

	return data, nil
}

// GetPlayerProfile returns the full profile: live-computed volume/money merged
// with the aggregate VIP + playing-style row from player_stats (if present).
func (db *DB) GetPlayerProfile(playerAddress string) (*models.PlayerProfile, error) {
	ctx, cancel := getContext()
	defer cancel()

	p := &models.PlayerProfile{PlayerAddress: playerAddress, VipTier: "bronze"}

	// Live volume/money — always fresh, independent of the aggregate refresh.
	// Sessions, actions and tournament entries are aggregated separately:
	// joining the tables on player_address alone cross-multiplies every
	// session row by the action count, inflating SUMs and COUNTs.
	// total_hands counts distinct hands the player posted or acted in
	// (hand_number is NULL only on rows backfill couldn't match); buy-ins and
	// cash-outs include tournament registrations, refunds and payouts, all in
	// micro-USDC (indexer#26). Session money counts only event-recorded rows:
	// derived tournament sessions mirror tournament_entries, which is already
	// added — summing both counted MTT money twice (indexer#39).
	err := db.QueryRowContext(ctx, `
		SELECT
			a.total_hands,
			a.total_actions,
			s.total_buy_ins + t.buy_ins,
			s.total_cash_outs + t.payouts + t.refunds,
			(s.total_cash_outs + t.payouts + t.refunds) - (s.total_buy_ins + t.buy_ins) as net_profit,
			s.session_count,
			s.avg_session_length,
			s.games_played
		FROM
			(SELECT
				COUNT(*) as session_count,
				COUNT(DISTINCT game_id) as games_played,
				COALESCE(SUM(buy_in_amount) FILTER (WHERE source = 'event'), 0) as total_buy_ins,
				COALESCE(SUM(cash_out_amount) FILTER (WHERE source = 'event'), 0) as total_cash_outs,
				COALESCE(AVG(NULLIF(leave_block - join_block, 0)), 0) as avg_session_length
			FROM player_sessions
			WHERE player_address = $1) s,
			(SELECT
				COUNT(*) as total_actions,
				COUNT(DISTINCT (game_id, hand_number)) FILTER (WHERE hand_number IS NOT NULL
					AND action IN ('post-small-blind','post-big-blind','bet','call','raise',
						'check','fold','all-in','show','muck','timeout')) as total_hands
			FROM player_actions
			WHERE player_address = $1) a,
			(SELECT
				COALESCE(SUM(buy_in), 0) as buy_ins,
				COALESCE(SUM(refund), 0) as refunds,
				COALESCE(SUM(payout), 0) as payouts
			FROM tournament_entries
			WHERE player_address = $1) t
	`, playerAddress).Scan(
		&p.TotalHands, &p.TotalActions, &p.TotalBuyIns, &p.TotalCashOuts,
		&p.NetProfit, &p.SessionCount, &p.AvgSessionLength, &p.GamesPlayed,
	)
	if err != nil && err != sql.ErrNoRows {
		return nil, fmt.Errorf("failed to get player volume: %w", err)
	}

	// Aggregate VIP + playing-style (from player_stats, populated by
	// refresh_all_player_stats). Absent row → keep the bronze/zero defaults.
	err = db.QueryRowContext(ctx, `
		SELECT
			vip_tier,
			get_rakeback_percentage(vip_tier),
			vip_points, total_rake_contributed, current_month_rake,
			vpip, pfr, aggression_factor, wtsd, won_at_showdown,
			total_bets, total_raises, total_calls, total_folds, total_checks,
			biggest_pot_won, biggest_hand_profit, longest_session_blocks,
			first_seen_block, last_seen_block, stats_updated_at
		FROM player_stats
		WHERE player_address = $1
	`, playerAddress).Scan(
		&p.VipTier, &p.RakebackPct,
		&p.VipPoints, &p.TotalRakeContributed, &p.CurrentMonthRake,
		&p.Vpip, &p.Pfr, &p.AggressionFactor, &p.Wtsd, &p.WonAtShowdown,
		&p.TotalBets, &p.TotalRaises, &p.TotalCalls, &p.TotalFolds, &p.TotalChecks,
		&p.BiggestPotWon, &p.BiggestHandProfit, &p.LongestSessionBlocks,
		&p.FirstSeenBlock, &p.LastSeenBlock, &p.StatsUpdatedAt,
	)
	if err != nil && err != sql.ErrNoRows {
		return nil, fmt.Errorf("failed to get player aggregate: %w", err)
	}

	return p, nil
}

// playerSortColumns whitelists sort keys → SQL columns (params are already
// oneof-validated; the map is a second guard against injection).
var playerSortColumns = map[string]string{
	"net_profit":             "net_profit",
	"total_hands":            "total_hands",
	"total_rake_contributed": "total_rake_contributed",
	"vip_points":             "vip_points",
	"last_seen_block":        "last_seen_block",
}

// SearchPlayers returns a paginated, sortable, address-searchable list from the
// aggregate player_stats table.
func (db *DB) SearchPlayers(params models.PlayerSearchParams) ([]models.PlayerListItem, int64, error) {
	ctx, cancel := getContext()
	defer cancel()

	sortCol, ok := playerSortColumns[params.Sort]
	if !ok {
		sortCol = "net_profit"
	}
	order := "DESC"
	if params.Order == "asc" {
		order = "ASC"
	}

	// Case-insensitive substring match on the address (empty → all players).
	searchArg := "%" + params.Search + "%"

	var total int64
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM player_stats WHERE player_address ILIKE $1`,
		searchArg,
	).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count players: %w", err)
	}

	query := fmt.Sprintf(`
		SELECT
			player_address, vip_tier, get_rakeback_percentage(vip_tier),
			total_hands, total_actions, net_profit, total_rake_contributed, last_seen_block
		FROM player_stats
		WHERE player_address ILIKE $1
		ORDER BY %s %s NULLS LAST, player_address ASC
		LIMIT $2 OFFSET $3
	`, sortCol, order)

	rows, err := db.QueryContext(ctx, query, searchArg, params.Limit, params.Offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query players: %w", err)
	}
	defer rows.Close()

	players := []models.PlayerListItem{}
	for rows.Next() {
		var it models.PlayerListItem
		if err := rows.Scan(
			&it.PlayerAddress, &it.VipTier, &it.RakebackPct,
			&it.TotalHands, &it.TotalActions, &it.NetProfit,
			&it.TotalRakeContributed, &it.LastSeenBlock,
		); err != nil {
			return nil, 0, fmt.Errorf("failed to scan player: %w", err)
		}
		players = append(players, it)
	}

	return players, total, nil
}

// sessionFilterSQL matches a player's sessions, optionally at one game format and/or variant.
// A filter on a field excludes sessions whose game the indexer hasn't recorded.
const sessionFilterSQL = `
		FROM player_sessions s
		LEFT JOIN games g ON g.game_id = s.game_id
		WHERE s.player_address = $1
		  AND ($2 = '' OR g.game_format = $2)
		  AND ($3 = '' OR g.game_variant = $3)`

// GetPlayerSessions retrieves a page of player game sessions, newest first, with each
// session's game format, variant and tournament from the games table.
func (db *DB) GetPlayerSessions(playerAddress string, filter models.SessionFilter, limit, offset int) ([]models.PlayerSession, int64, error) {
	ctx, cancel := getContext()
	defer cancel()

	var total int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*)`+sessionFilterSQL, playerAddress, filter.GameFormat, filter.GameVariant).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count sessions: %w", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT s.player_address, s.game_id, s.join_block, s.leave_block, s.buy_in_amount, s.cash_out_amount, s.indexed_at,
		       g.game_format, g.game_variant, g.tournament_id`+sessionFilterSQL+`
		ORDER BY s.join_block DESC
		LIMIT $4 OFFSET $5
	`, playerAddress, filter.GameFormat, filter.GameVariant, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query sessions: %w", err)
	}
	defer rows.Close()

	sessions := []models.PlayerSession{} // an empty page is [], not null
	for rows.Next() {
		var session models.PlayerSession
		if err := rows.Scan(&session.PlayerAddress, &session.GameID, &session.JoinBlock, &session.LeaveBlock, &session.BuyInAmount, &session.CashOutAmount, &session.CreatedAt,
			&session.GameFormat, &session.GameVariant, &session.TournamentID); err != nil {
			return nil, 0, fmt.Errorf("failed to scan session: %w", err)
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to read sessions: %w", err)
	}

	return sessions, total, nil
}

// GetPlayerSessionGames counts a player's sessions per game format and variant, across all
// their sessions (not one filtered page), most played first. Sessions at a game the indexer
// hasn't recorded are left out.
func (db *DB) GetPlayerSessionGames(playerAddress string) ([]models.SessionGameCount, error) {
	ctx, cancel := getContext()
	defer cancel()

	rows, err := db.QueryContext(ctx, `
		SELECT g.game_format, g.game_variant, COUNT(*)
		FROM player_sessions s
		JOIN games g ON g.game_id = s.game_id
		WHERE s.player_address = $1 AND g.game_format IS NOT NULL AND g.game_variant IS NOT NULL
		GROUP BY g.game_format, g.game_variant
		ORDER BY COUNT(*) DESC, g.game_format, g.game_variant
	`, playerAddress)
	if err != nil {
		return nil, fmt.Errorf("failed to count session games: %w", err)
	}
	defer rows.Close()

	games := []models.SessionGameCount{}
	for rows.Next() {
		var game models.SessionGameCount
		if err := rows.Scan(&game.GameFormat, &game.GameVariant, &game.Sessions); err != nil {
			return nil, fmt.Errorf("failed to scan session game: %w", err)
		}
		games = append(games, game)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read session games: %w", err)
	}
	return games, nil
}

// GetPlayerHands lists the finished hands a wallet played, newest first.
func (db *DB) GetPlayerHands(playerAddress string, limit, offset int) ([]models.PlayerHand, int64, error) {
	ctx, cancel := getContext()
	defer cancel()

	var total int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM hand_players WHERE player_address = $1`, playerAddress).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count player hands: %w", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT hp.game_id, hp.hand_number, hp.seat, hp.status, hp.won_amount, hp.block_height, hp.ended_at,
		       COALESCE(hr.community_cards, '{}'), COALESCE(hr.winner_count, 0)
		FROM hand_players hp
		LEFT JOIN hand_results hr ON hr.game_id = hp.game_id AND hr.hand_number = hp.hand_number
		WHERE hp.player_address = $1
		ORDER BY hp.block_height DESC, hp.hand_number DESC
		LIMIT $2 OFFSET $3
	`, playerAddress, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query player hands: %w", err)
	}
	defer rows.Close()

	hands := []models.PlayerHand{}
	for rows.Next() {
		var hand models.PlayerHand
		if err := rows.Scan(&hand.GameID, &hand.HandNumber, &hand.Seat, &hand.Status, &hand.WonAmount, &hand.BlockHeight, &hand.EndedAt,
			pq.Array(&hand.CommunityCards), &hand.WinnerCount); err != nil {
			return nil, 0, fmt.Errorf("failed to scan player hand: %w", err)
		}
		hands = append(hands, hand)
	}

	return hands, total, rows.Err()
}

// GetIndexingStatus retrieves indexing progress and statistics
func (db *DB) GetIndexingStatus() (*models.IndexingStatus, error) {
	ctx, cancel := getContext()
	defer cancel()

	status := &models.IndexingStatus{}

	// Get indexing progress from progress table and poker hands
	err := db.QueryRowContext(ctx, `
		SELECT
			COALESCE((SELECT last_scanned_block FROM indexing_progress WHERE id = 1), 0) as last_scanned,
			COALESCE((SELECT total_blocks_scanned FROM indexing_progress WHERE id = 1), 0) as total_scanned,
			COALESCE((SELECT MAX(block_height) FROM poker_hands), 0) as last_block_with_hand,
			COALESCE((SELECT MIN(block_height) FROM poker_hands), 0) as first_block_with_hand,
			COALESCE((SELECT COUNT(*) FROM poker_hands), 0) as total_hands,
			COALESCE((SELECT COUNT(DISTINCT game_id) FROM poker_hands), 0) as total_games
	`).Scan(
		&status.LastBlockIndexed,
		&status.BlocksIndexed,
		&status.TotalBlocks, // Temporarily using this for last block with hand
		&status.FirstBlockIndexed,
		&status.TotalHands,
		&status.TotalGames,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to get indexing status: %w", err)
	}

	// Calculate percentage (blocks scanned vs last scanned block)
	if status.LastBlockIndexed > 0 {
		status.PercentComplete = float64(status.BlocksIndexed) / float64(status.LastBlockIndexed) * 100
	}

	// TotalBlocks will be set to 0 (we don't know total chain height from DB)
	status.TotalBlocks = 0

	return status, nil
}
