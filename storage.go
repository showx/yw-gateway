package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mysqlclient "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Config struct {
	UsagePort       int           `yaml:"usage_port"`
	Port            int           `yaml:"port"`
	LAN             string        `yaml:"lan_ip"`
	LANTLS          bool          `yaml:"lan_tls"`
	LANUseUsageCert bool          `yaml:"lan_tls_use_usage_cert"`
	LANHTTPCompat   bool          `yaml:"lan_http_compat"`
	Concurrency     int           `yaml:"concurrency"`
	Timeout         int           `yaml:"timeout"`
	TimeoutPolicy   timeoutPolicy `yaml:"timeout_policy"`
	Timezone        string        `yaml:"timezone"`

	ResponsesMaxMiB  int `yaml:"responses_max_body_mib"`
	ChatGPTOutputKiB int `yaml:"chatgpt_default_output_kib"`
}

type App struct {
	active          activeRequests
	chatGPTSlots    chatGPTSlots
	transcripts     transcriptControl
	usageURL        string
	usageCA         []byte
	usageCert       *usageCertificateStatus
	sharedTLS       *tls.Config
	lanHTTPLastSeen atomic.Pointer[time.Time]
	teamAuth        teamSessions
	breakers        channelBreakers
	network         networkMonitor
	browserLogin    sync.Mutex
	oauth           oauthManager
	employeeOAuth   employeeOAuthManager
	db              *gorm.DB
	cfg             Config
	loc             *time.Location
	client          *http.Client
	codexRequest    codexSender
	imageRefs       imageRefCache
	generated       generatedPreviews
	box             cipher.AEAD
	mu              sync.Mutex
	sessions        map[string]time.Time
	sessionHours    atomic.Int32
	failures        []time.Time
	lanBase         string
	lanCertExpiry   *time.Time
	windowJobs      sync.Map
	quotaRefresh    channelQuotaSchedule

	employeeWrites sync.Mutex
	largeBodyBytes atomic.Int64
	relayLimits    relayLimits
	trafficPolicy  atomic.Pointer[trafficPolicy]
	usageAlertMu   sync.Mutex
}

type Principal struct {
	EmployeeName      string
	Local             bool
	EmployeeID, KeyID uint64
	TeamID            uint64
	Models            []string
	ChannelIDs        []uint64
}
type Route struct {
	ChatProfile                                   string
	chatAccount                                   string
	ChatLAN                                       bool
	privateChannel                                bool
	ChannelID                                     uint64
	ConfigTag                                     string
	Protocol                                      string
	Name, UpstreamModel, BaseURL, APIKey, Channel string
	InputPrice, OutputPrice                       float64
	CacheReadPrice, CacheWritePrice               *float64
}

type Admin struct {
	ID       uint64 `gorm:"primaryKey"`
	Password string `gorm:"size:100;not null"`
}
type Employee struct {
	ID             uint64     `json:"id"`
	TeamID         uint64     `gorm:"index;not null;default:0" json:"team_id"`
	TeamJoinedAt   *time.Time `json:"team_joined_at"`
	TeamName       string     `gorm:"-" json:"team_name"`
	TeamChannelIDs []uint64   `gorm:"-" json:"team_channel_ids,omitempty"`
	TeamModels     []string   `gorm:"-" json:"team_models,omitempty"`
	Name           string     `gorm:"size:96;not null" json:"name"`
	Department     string     `gorm:"size:96" json:"-"` // Legacy data only. Membership is determined by TeamID.
	Enabled        bool       `json:"enabled"`
	RPM            *int       `json:"rpm"` // NULL inherits the global policy, zero disables this limit.
	Models         []string   `gorm:"serializer:json;type:json" json:"models"`
	// SQL NULL preserves legacy permissions. [] has no personal grants but can inherit.
	ChannelIDs                       []uint64  `gorm:"serializer:json;type:json" json:"channel_ids"`
	Daily, Weekly, Monthly, Lifetime int64     `json:"-"`
	CreatedAt                        time.Time `json:"created_at"`
}
type EmployeeKey struct {
	ID         uint64     `json:"id"`
	EmployeeID uint64     `gorm:"index;not null" json:"-"`
	Name       string     `gorm:"size:96;not null" json:"name"`
	Prefix     string     `gorm:"size:20" json:"prefix"`
	Digest     string     `gorm:"type:char(64);uniqueIndex;not null" json:"-"`
	Enabled    bool       `json:"enabled"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `gorm:"index" json:"expires_at"`
	ReplacedBy *uint64    `json:"replaced_by"`
}
type Channel struct {
	// NULL denotes an administrator-managed channel. An employee owns at
	// most one private channel, even while that channel is disconnected.
	OwnerEmployeeID *uint64             `gorm:"uniqueIndex" json:"owner_employee_id,omitempty"`
	Breaker         *ChannelBreakerView `gorm:"-" json:"breaker,omitempty"`
	AuthType        string              `gorm:"size:16;not null;default:api_key" json:"auth_type"`
	ChatProfile     string              `gorm:"size:48" json:"-"`
	Email           string              `gorm:"size:254" json:"email,omitempty"`
	Plan            string              `gorm:"size:64" json:"plan,omitempty"`
	WindowData      string              `gorm:"type:text" json:"-"`
	Protocol        string              `gorm:"size:24;not null;default:openai" json:"protocol"`
	ID              uint64              `json:"id"`
	Name            string              `gorm:"size:96;uniqueIndex" json:"name"`
	BaseURL         string              `gorm:"size:512" json:"base_url"`
	Secret          string              `gorm:"type:text" json:"-"`
	Priority        int                 `json:"priority"`
	Enabled         bool                `json:"enabled"`
	HasKey          bool                `gorm:"-" json:"has_key"`
}
type Model struct {
	ID            uint64  `json:"id"`
	Name          string  `gorm:"type:varchar(150) COLLATE utf8mb4_bin;uniqueIndex:idx_route" json:"name"`
	ChannelID     uint64  `gorm:"uniqueIndex:idx_route;index" json:"channel_id"`
	UpstreamModel string  `gorm:"size:150" json:"upstream_model"`
	Enabled       bool    `json:"enabled"`
	InputPrice    float64 `gorm:"type:decimal(16,6)" json:"input_price"`
	OutputPrice   float64 `gorm:"type:decimal(16,6)" json:"output_price"`
	// NULL follows the upstream model's rates. An explicit zero is free.
	CacheReadPrice  *float64 `gorm:"type:decimal(16,6)" json:"cache_read_price"`
	CacheWritePrice *float64 `gorm:"type:decimal(16,6)" json:"cache_write_price"`
}

// Amounts in billing records use integer billionths of one US dollar.
type Call struct {
	ID            uint64     `json:"id"`
	RequestID     string     `gorm:"size:64;uniqueIndex" json:"request_id"`
	CreatedAt     time.Time  `gorm:"index;index:idx_bill,priority:2;index:idx_call_key,priority:2;index:idx_call_channel,priority:2" json:"created_at"`
	EmployeeID    uint64     `gorm:"index:idx_bill,priority:1;index:idx_employee_settled,priority:1" json:"employee_id"`
	SettledAt     *time.Time `gorm:"index;index:idx_employee_settled,priority:2" json:"-"`
	Employee      string     `gorm:"size:96" json:"employee"`
	Department    string     `gorm:"size:96" json:"-"` // Retain historical values without exposing them as groups.
	KeyID         uint64     `gorm:"index:idx_call_key,priority:1" json:"key_id"`
	KeyName       string     `gorm:"size:96" json:"key_name"`
	Model         string     `gorm:"size:150" json:"model"`
	Channel       string     `gorm:"size:96" json:"channel"`
	ChannelID     uint64     `gorm:"not null;default:0;index:idx_call_channel,priority:1" json:"channel_id"`
	AuthType      string     `gorm:"size:16;not null;default:''" json:"auth_type"`
	UpstreamModel string     `gorm:"size:150;not null;default:''" json:"upstream_model"`
	InputTokens   int64      `json:"input_tokens"`
	OutputTokens  int64      `json:"output_tokens"`
	// Both cache counters are included in InputTokens.
	CacheReadTokens  int64 `gorm:"not null;default:0" json:"cache_read_tokens"`
	CacheWriteTokens int64 `gorm:"not null;default:0" json:"cache_write_tokens"`
	InputEstimated   bool  `gorm:"not null;default:false" json:"input_estimated"`
	OutputEstimated  bool  `gorm:"not null;default:false" json:"output_estimated"`
	// Snapshot effective USD per million at settlement. Older calls have no snapshot.
	InputPrice      *float64   `gorm:"type:decimal(18,8)" json:"input_price,omitempty"`
	OutputPrice     *float64   `gorm:"type:decimal(18,8)" json:"output_price,omitempty"`
	CacheReadPrice  *float64   `gorm:"type:decimal(18,8)" json:"cache_read_price,omitempty"`
	CacheWritePrice *float64   `gorm:"type:decimal(18,8)" json:"cache_write_price,omitempty"`
	Amount          int64      `json:"-"`
	Overage         int64      `gorm:"not null;default:0;index:idx_review,priority:3" json:"-"`
	Uncertain       bool       `gorm:"not null;default:false;index:idx_review,priority:2" json:"uncertain"`
	ReviewedAt      *time.Time `gorm:"index:idx_review,priority:1" json:"reviewed_at"`
	ReviewResult    string     `gorm:"size:16;not null;default:''" json:"review_result"`
	Held            int64      `json:"-"`
	Status          int        `json:"status"`
	DurationMs      int64      `json:"duration_ms"`
	TimingData      string     `gorm:"type:text" json:"-"`
	Error           string     `gorm:"size:256" json:"error"`
	Estimated       bool       `json:"estimated"`
}

const scale = 1_000_000_000

func dollars(n int64) float64 { return float64(n) / scale }
func units(x float64) int64   { return int64(math.Round(x * scale)) }
func random(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}
func requestUUID() string {
	key := random(16)
	key[6], key[8] = key[6]&0x0f|0x40, key[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", key[:4], key[4:6], key[6:8], key[8:10], key[10:])
}

func token() string          { return base64.RawURLEncoding.EncodeToString(random(32)) }
func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func secretBox(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("本地加密密钥无效，请恢复 .private/vault.key")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}
func loadBox(db *gorm.DB) (cipher.AEAD, error) {
	const path = ".private/vault.key"
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		var n int64
		if e := db.Model(&Channel{}).Where("secret <> ''").Count(&n).Error; e != nil {
			return nil, e
		}
		if n == 0 {
			if e := db.Model(&WindowMonitor{}).Where("secret <> ''").Count(&n).Error; e != nil {
				return nil, e
			}
		}
		if n == 0 {
			if e := db.Model(&transcriptRecord{}).Count(&n).Error; e != nil {
				return nil, e
			}
		}
		if n != 0 {
			return nil, errors.New("已有加密数据，缺少 .private/vault.key，请恢复原密钥")
		}
		b = random(32)
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, e
		}
		_, err = f.Write(b)
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return nil, err
	}
	return secretBox(b)
}
func (a *App) seal(s string) string {
	nonce := random(a.box.NonceSize())
	return base64.RawStdEncoding.EncodeToString(a.box.Seal(nonce, nonce, []byte(s), nil))
}
func (a *App) unseal(s string) (string, error) {
	b, err := base64.RawStdEncoding.DecodeString(s)
	n := a.box.NonceSize()
	if err != nil || len(b) < n {
		return "", errors.New("渠道密钥格式错误")
	}
	plain, err := a.box.Open(nil, b[:n], b[n:], nil)
	return string(plain), err
}

func openDatabase(loc *time.Location, config *gorm.Config, path string) (*gorm.DB, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("未找到数据库配置，请使用启动脚本初始化 MySQL")
	}
	var m struct {
		Host, User, Password, Database string
		Port                           int
	}
	if json.Unmarshal([]byte(strings.TrimPrefix(string(b), "\ufeff")), &m) != nil || m.Database == "" || m.User == "" || m.Password == "" || m.Port < 1 || m.Host != "127.0.0.1" {
		return nil, errors.New("请检查 .private/mysql.json 配置")
	}
	cfg := mysqlclient.NewConfig()
	cfg.User = m.User
	cfg.Passwd = m.Password
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
	cfg.TLSConfig = "skip-verify"
	cfg.DBName = m.Database
	cfg.Loc = loc
	cfg.ParseTime = true
	cfg.Timeout = 4 * time.Second
	cfg.ReadTimeout = 20 * time.Second
	cfg.WriteTimeout = 20 * time.Second
	cfg.Params = map[string]string{"charset": "utf8mb4", "time_zone": "'+08:00'"}
	config.Logger = logger.Default.LogMode(logger.Silent)
	config.TranslateError = true
	config.NowFunc = func() time.Time { return time.Now().In(loc) }
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), config)
	if err != nil {
		return nil, fmt.Errorf("无法连接本机 MySQL 端口 %d，请确认服务和授权", m.Port)
	}
	sql, err := db.DB()
	if err != nil {
		return nil, err
	}
	sql.SetMaxOpenConns(24)
	sql.SetMaxIdleConns(6)
	sql.SetConnMaxLifetime(4 * time.Minute)
	return db, nil
}
func migrate(db *gorm.DB) error {
	return db.Set("gorm:table_options", "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4").AutoMigrate(&Admin{}, &Employee{}, &EmployeeKey{}, &Channel{}, &Model{}, &Call{}, &WindowMonitor{}, &AuditEvent{}, &Team{}, &TeamLeader{}, &transcriptSetting{}, &transcriptRecord{}, &relaySetting{}, &chatGPTOutputSetting{}, &trafficPolicy{}, &usageAlert{}, &channelQuotaSetting{}, &sessionSetting{}, &portalSession{})
}
func newApp(db *gorm.DB, cfg Config, loc *time.Location, box cipher.AEAD) *App {
	if cfg.TimeoutPolicy == (timeoutPolicy{}) {
		cfg.TimeoutPolicy = defaultTimeoutPolicy()
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.MaxIdleConnsPerHost = 16
	// Relay attempts share one per-request context deadline. The client
	// timeout below still bounds discovery and account-management calls.
	tr.ResponseHeaderTimeout = 0
	return &App{db: db, cfg: cfg, loc: loc, box: box, codexRequest: doChatGPT, sessions: map[string]time.Time{}, client: &http.Client{
		Transport: tr, Timeout: time.Duration(cfg.Timeout) * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}
