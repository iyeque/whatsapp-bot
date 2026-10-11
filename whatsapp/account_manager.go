package whatsapp

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// AccountManager handles multiple WhatsApp bot instances
type AccountManager struct {
	container   *sqlstore.Container
	bots        map[string]*Bot
	logger      waLog.Logger
	mutex       sync.RWMutex
	vectorStore *VectorStore
	SqlDB       *sql.DB
}

// NewAccountManager creates a new account manager
func NewAccountManager(dbPath string, logger waLog.Logger) (*AccountManager, error) {
	container, err := sqlstore.New(context.Background(), "sqlite", dbPath, logger)
	if err != nil {
		return nil, fmt.Errorf("failed to create store: %v", err)
	}

	vs, err := NewVectorStore()
	if err != nil {
		return nil, fmt.Errorf("failed to create shared vector store: %v", err)
	}

	sqlDB, err := sql.Open("sqlite", "file:bot_data.db?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-64000)&_pragma=busy_timeout(30000)&cache=shared&mode=rwc")
	if err != nil {
		return nil, fmt.Errorf("failed to open shared bot database: %v", err)
	}
	sqlDB.SetMaxOpenConns(1) // Single writer to avoid cache=shared mutex contention

	return &AccountManager{
		container:   container,
		bots:        make(map[string]*Bot),
		logger:      logger,
		vectorStore: vs,
		SqlDB:       sqlDB,
	}, nil
}

// CreateNewBot creates a new bot instance
func (am *AccountManager) CreateNewBot() (*Bot, error) {
	deviceStore := am.container.NewDevice()
	client := whatsmeow.NewClient(deviceStore, am.logger)

	am.mutex.Lock()
	botID := fmt.Sprintf("bot_%d", len(am.bots)+1)
	bot, err := NewBot(client, am.container, am, botID)
	if err != nil {
		am.mutex.Unlock()
		return nil, fmt.Errorf("failed to create bot: %w", err)
	}
	am.bots[botID] = bot
	am.mutex.Unlock()

	return bot, nil
}

// ListBots returns all active bot instances
func (am *AccountManager) ListBots() map[string]*Bot {
	am.mutex.RLock()
	defer am.mutex.RUnlock()

	// Create a copy to avoid concurrent access issues
	bots := make(map[string]*Bot)
	for id, bot := range am.bots {
		bots[id] = bot
	}
	return bots
}

// GetBot retrieves a specific bot by ID
func (am *AccountManager) GetBot(botID string) (*Bot, bool) {
	am.mutex.RLock()
	defer am.mutex.RUnlock()
	bot, exists := am.bots[botID]
	return bot, exists
}

// DisconnectAll safely disconnects all bots
func (am *AccountManager) DisconnectAll() {
	am.mutex.Lock()
	defer am.mutex.Unlock()

	for _, bot := range am.bots {
		if bot.client != nil {
			bot.client.Disconnect()
		}
	}
}

// RemoveBot disconnects and removes a bot instance
func (am *AccountManager) RemoveBot(botID string) error {
	am.mutex.Lock()
	defer am.mutex.Unlock()

	bot, exists := am.bots[botID]
	if !exists {
		return fmt.Errorf("bot %s not found", botID)
	}

	if bot.client != nil {
		bot.client.Disconnect()
	}
	delete(am.bots, botID)
	return nil
}

// Close closes the account manager and all associated resources
func (am *AccountManager) Close() error {
	am.DisconnectAll()
	return am.container.Close()
}

// LoadBots loads existing bot instances from the database
func (am *AccountManager) LoadBots() error {
	devices, err := am.container.GetAllDevices(context.Background())
	log.Info().Int("devices", len(devices)).Err(err).Msg("LoadBots: GetAllDevices result")
	if err != nil {
		return fmt.Errorf("failed to get devices: %v", err)
	}

	for i, device := range devices {
		client := whatsmeow.NewClient(device, am.logger)

		am.mutex.Lock()
		botID := fmt.Sprintf("bot_%d", len(am.bots)+1)
		bot, err := NewBot(client, am.container, am, botID)
		if err != nil {
			am.mutex.Unlock()
			am.logger.Errorf("Failed to create bot: %v", err)
			continue
		}
		am.bots[botID] = bot
		am.mutex.Unlock()

		log.Info().Int("idx", i).Str("bot", botID).Msg("LoadBots: about to start connect goroutine")
		go func(b *Bot, idx int) {
			log.Info().Int("idx", idx).Msg("LoadBots: starting connect goroutine")
			// Stagger bot connections so they don't all hit WhatsApp sync + OpenRouter at the same time
			staggerSec := time.Duration(idx) * 8 * time.Second
			time.Sleep(staggerSec)

			maxRetries := 5
			for i := 0; i < maxRetries; i++ {
				if err := b.Connect(); err != nil {
					am.logger.Errorf("Failed to connect bot (attempt %d/%d): %v", i+1, maxRetries, err)
					if i < maxRetries-1 {
						time.Sleep(10 * time.Second)
						continue
					}
				} else {
					return // Connected successfully
				}
			}
		}(bot, i)
	}

	return nil
}
