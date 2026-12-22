package publisher

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

// MQTTConfig configures the pure-stdlib MQTT 3.1.1 client.
type MQTTConfig struct {
	Broker      string // e.g. tcp://127.0.0.1:1883, tls://broker:8883, or host:port
	ClientID    string
	Username    string
	Password    string
	UseTLS      bool
	KeepAlive   time.Duration
	WillTopic   string
	WillPayload string
}

// MQTTClient is a lightweight zero-dependency MQTT 3.1.1 client (QoS 0 pub/sub)
// with handshake/write deadlines and automatic exponential-backoff reconnect.
type MQTTClient struct {
	cfg                MQTTConfig
	onMessage          func(topic string, payload []byte)
	onReconnect        func()
	handshakeTimeout   time.Duration
	writeTimeout       time.Duration
	reconnectBaseDelay time.Duration

	writeMu      sync.Mutex
	conn         net.Conn
	connGen      uint64
	reconnecting atomic.Bool
	closed       atomic.Bool

	subMu     sync.Mutex
	subTopics []string

	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	nextPID atomic.Uint32
}

// NewMQTTClient constructs an MQTT 3.1.1 client.
func NewMQTTClient(cfg MQTTConfig, onMessage func(topic string, payload []byte)) *MQTTClient {
	if cfg.ClientID == "" {
		cfg.ClientID = "mimate"
	}
	if cfg.KeepAlive <= 0 {
		cfg.KeepAlive = 30 * time.Second
	}
	return &MQTTClient{
		cfg:                cfg,
		onMessage:          onMessage,
		handshakeTimeout:   10 * time.Second,
		writeTimeout:       5 * time.Second,
		reconnectBaseDelay: 2 * time.Second,
	}
}

func parseBrokerAddr(broker string, forceTLS bool) (addr string, useTLS bool, err error) {
	if broker == "" {
		return "", false, errors.New("mqtt: empty broker address")
	}
	useTLS = forceTLS
	if strings.Contains(broker, "://") {
		u, perr := url.Parse(broker)
		if perr != nil {
			return "", false, perr
		}
		switch strings.ToLower(u.Scheme) {
		case "tcp", "mqtt":
		case "ssl", "tls", "mqtts":
			useTLS = true
		default:
			return "", false, fmt.Errorf("mqtt: unsupported scheme %q", u.Scheme)
		}
		addr = u.Host
		if _, _, serr := net.SplitHostPort(addr); serr != nil {
			if useTLS {
				addr += ":8883"
			} else {
				addr += ":1883"
			}
		}
		return addr, useTLS, nil
	}
	if _, _, serr := net.SplitHostPort(broker); serr != nil {
		if useTLS {
			broker += ":8883"
		} else {
			broker += ":1883"
		}
	}
	return broker, useTLS, nil
}

// Dial connects, completes MQTT 3.1.1 CONNECT/CONNACK within handshakeTimeout,
// and starts reader & keepalive loops with automatic reconnect on drop.
func (c *MQTTClient) Dial(parent context.Context) error {
	c.closed.Store(false)
	c.ctx, c.cancel = context.WithCancel(parent)
	if err := c.dialOnce(c.ctx); err != nil {
		c.cancel()
		return err
	}
	return nil
}

func (c *MQTTClient) dialOnce(ctx context.Context) error {
	addr, useTLS, err := parseBrokerAddr(c.cfg.Broker, c.cfg.UseTLS)
	if err != nil {
		return err
	}
	hsTimeout := c.handshakeTimeout
	if hsTimeout <= 0 {
		hsTimeout = 10 * time.Second
	}
	dialer := &net.Dialer{Timeout: hsTimeout}
	var conn net.Conn
	if useTLS {
		td := &tls.Dialer{
			NetDialer: dialer,
			Config:    &tls.Config{MinVersion: tls.VersionTLS12},
		}
		conn, err = td.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("mqtt: dial %s failed: %w", addr, err)
	}

	_ = conn.SetDeadline(time.Now().Add(hsTimeout))
	if err := c.sendConnect(conn); err != nil {
		_ = conn.Close()
		return err
	}
	br := bufio.NewReader(conn)
	hdr, body, err := readMQTTPacket(br)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("mqtt: read CONNACK failed: %w", err)
	}
	if hdr>>4 != 2 || len(body) < 2 {
		_ = conn.Close()
		return errors.New("mqtt: invalid CONNACK packet")
	}
	if body[1] != 0 {
		_ = conn.Close()
		return fmt.Errorf("mqtt: broker rejected connection (code %d)", body[1])
	}
	_ = conn.SetDeadline(time.Time{})

	c.writeMu.Lock()
	if c.closed.Load() {
		c.writeMu.Unlock()
		_ = conn.Close()
		return context.Canceled
	}
	old := c.conn
	c.conn = conn
	c.connGen++
	gen := c.connGen
	c.writeMu.Unlock()
	if old != nil {
		_ = old.Close()
	}

	c.wg.Add(2)
	go c.readLoop(br, gen)
	go c.keepAliveLoop(gen)
	return nil
}

func (c *MQTTClient) sendConnect(conn net.Conn) error {
	var vh bytes.Buffer
	writeMQTTString(&vh, "MQTT")
	vh.WriteByte(4)     // MQTT 3.1.1
	flags := byte(0x02) // CleanSession
	if c.cfg.WillTopic != "" {
		flags |= 0x04 | 0x20 // Will flag + Will retain
	}
	if c.cfg.Username != "" {
		flags |= 0x80
	}
	if c.cfg.Password != "" {
		flags |= 0x40
	}
	vh.WriteByte(flags)
	_ = binary.Write(&vh, binary.BigEndian, uint16(c.cfg.KeepAlive.Seconds()))

	var pl bytes.Buffer
	writeMQTTString(&pl, c.cfg.ClientID)
	if c.cfg.WillTopic != "" {
		writeMQTTString(&pl, c.cfg.WillTopic)
		writeMQTTString(&pl, c.cfg.WillPayload)
	}
	if c.cfg.Username != "" {
		writeMQTTString(&pl, c.cfg.Username)
	}
	if c.cfg.Password != "" {
		writeMQTTString(&pl, c.cfg.Password)
	}

	payload := append(vh.Bytes(), pl.Bytes()...)
	pkt := encodeMQTTPacket(0x10, payload)
	_, err := conn.Write(pkt)
	return err
}

// Publish sends a QoS 0 MQTT PUBLISH message.
func (c *MQTTClient) Publish(topic string, retain bool, payload []byte) error {
	var body bytes.Buffer
	writeMQTTString(&body, topic)
	body.Write(payload)
	hdr := byte(0x30)
	if retain {
		hdr |= 0x01
	}
	return c.writePacket(encodeMQTTPacket(hdr, body.Bytes()))
}

// StartWithReconnect connects to the broker immediately, or starts the
// background exponential-backoff reconnect loop if the initial connection fails.
// It returns (false, err) with no background goroutine only if the broker config is invalid.
func (c *MQTTClient) StartWithReconnect(parent context.Context) (connected bool, err error) {
	if _, _, perr := parseBrokerAddr(c.cfg.Broker, c.cfg.UseTLS); perr != nil {
		return false, perr
	}
	c.closed.Store(false)
	c.ctx, c.cancel = context.WithCancel(parent)
	if derr := c.dialOnce(c.ctx); derr != nil {
		if c.reconnecting.CompareAndSwap(false, true) {
			c.wg.Add(1)
			go c.reconnectLoop()
		}
		return false, derr
	}
	c.subMu.Lock()
	topics := append([]string(nil), c.subTopics...)
	c.subMu.Unlock()
	for _, topic := range topics {
		if serr := c.sendSubscribe(topic); serr != nil {
			c.writeMu.Lock()
			if c.conn != nil {
				_ = c.conn.Close()
				c.conn = nil
			}
			c.writeMu.Unlock()
			if c.reconnecting.CompareAndSwap(false, true) {
				c.wg.Add(1)
				go c.reconnectLoop()
			}
			return false, serr
		}
	}
	return true, nil
}

func (c *MQTTClient) addSubscription(topic string) {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	for _, t := range c.subTopics {
		if t == topic {
			return
		}
	}
	c.subTopics = append(c.subTopics, topic)
}

// Subscribe sends a QoS 0 MQTT SUBSCRIBE request for topic filter and remembers
// it for automatic re-subscription after reconnect.
func (c *MQTTClient) Subscribe(topic string) error {
	c.addSubscription(topic)
	return c.sendSubscribe(topic)
}

func (c *MQTTClient) sendSubscribe(topic string) error {
	pid := uint16(c.nextPID.Add(1))
	if pid == 0 {
		pid = uint16(c.nextPID.Add(1))
	}
	var body bytes.Buffer
	_ = binary.Write(&body, binary.BigEndian, pid)
	writeMQTTString(&body, topic)
	body.WriteByte(0x00) // QoS 0
	return c.writePacket(encodeMQTTPacket(0x82, body.Bytes()))
}

// Close gracefully sends DISCONNECT and terminates background goroutines.
func (c *MQTTClient) Close() error {
	c.closed.Store(true)
	c.writeMu.Lock()
	conn := c.conn
	c.conn = nil
	c.writeMu.Unlock()
	if c.cancel != nil {
		c.cancel()
	}
	if conn != nil {
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = conn.Write([]byte{0xE0, 0x00})
		_ = conn.Close()
	}
	c.wg.Wait()
	return nil
}

func (c *MQTTClient) writePacket(pkt []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.conn == nil {
		return errors.New("mqtt: not connected")
	}
	wt := c.writeTimeout
	if wt <= 0 {
		wt = 5 * time.Second
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(wt))
	_, err := c.conn.Write(pkt)
	return err
}

func (c *MQTTClient) triggerReconnect(gen uint64) {
	if c.closed.Load() || c.ctx == nil || c.ctx.Err() != nil {
		return
	}
	c.writeMu.Lock()
	stale := gen != c.connGen
	if !stale && c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
	c.writeMu.Unlock()
	if stale {
		return
	}
	if !c.reconnecting.CompareAndSwap(false, true) {
		return
	}
	c.wg.Add(1)
	go c.reconnectLoop()
}

func (c *MQTTClient) reconnectLoop() {
	defer c.wg.Done()
	defer c.reconnecting.Store(false)

	delay := c.reconnectBaseDelay
	if delay <= 0 {
		delay = 2 * time.Second
	}
	const maxDelay = 60 * time.Second

	for {
		if c.closed.Load() || c.ctx.Err() != nil {
			return
		}
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(delay):
		}

		if err := c.dialOnce(c.ctx); err != nil {
			if c.closed.Load() || c.ctx.Err() != nil {
				return
			}
			slog.Warn("mqtt_reconnect_failed", "module", "mqtt", "retry_in", delay.String(), "err", err.Error())
			delay *= 2
			if delay > maxDelay {
				delay = maxDelay
			}
			continue
		}

		c.subMu.Lock()
		topics := append([]string(nil), c.subTopics...)
		c.subMu.Unlock()
		resubOK := true
		for _, topic := range topics {
			if err := c.sendSubscribe(topic); err != nil {
				slog.Warn("mqtt_resubscribe_failed", "module", "mqtt", "topic", topic, "err", err.Error())
				resubOK = false
				break
			}
		}
		if !resubOK {
			c.writeMu.Lock()
			if c.conn != nil {
				_ = c.conn.Close()
				c.conn = nil
			}
			c.writeMu.Unlock()
			delay *= 2
			if delay > maxDelay {
				delay = maxDelay
			}
			continue
		}

		slog.Info("mqtt_reconnected", "module", "mqtt", "topics", len(topics))
		if c.onReconnect != nil {
			c.onReconnect()
		}
		return
	}
}

func (c *MQTTClient) keepAliveLoop(gen uint64) {
	defer c.wg.Done()
	interval := c.cfg.KeepAlive / 2
	if interval < time.Second {
		interval = time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			c.writeMu.Lock()
			stale := gen != c.connGen
			c.writeMu.Unlock()
			if stale {
				return
			}
			if err := c.writePacket([]byte{0xC0, 0x00}); err != nil {
				c.triggerReconnect(gen)
				return
			}
		}
	}
}

func (c *MQTTClient) readLoop(br *bufio.Reader, gen uint64) {
	defer c.wg.Done()
	for {
		hdr, body, err := readMQTTPacket(br)
		if err != nil {
			c.triggerReconnect(gen)
			return
		}
		pktType := hdr >> 4
		if pktType != 3 { // PUBLISH
			continue
		}
		qos := (hdr >> 1) & 0x03
		if len(body) < 2 {
			continue
		}
		tlen := int(binary.BigEndian.Uint16(body[:2]))
		pos := 2 + tlen
		if pos > len(body) {
			continue
		}
		topic := string(body[2:pos])
		if qos > 0 {
			if pos+2 > len(body) {
				continue
			}
			pid := body[pos : pos+2]
			pos += 2
			if qos == 1 {
				_ = c.writePacket([]byte{0x40, 0x02, pid[0], pid[1]}) // PUBACK
			}
		}
		payload := append([]byte(nil), body[pos:]...)
		if c.onMessage != nil {
			c.onMessage(topic, payload)
		}
	}
}

func writeMQTTString(buf *bytes.Buffer, s string) {
	_ = binary.Write(buf, binary.BigEndian, uint16(len(s)))
	buf.WriteString(s)
}

func encodeMQTTPacket(hdr byte, body []byte) []byte {
	var out bytes.Buffer
	out.WriteByte(hdr)
	x := len(body)
	for {
		b := byte(x % 128)
		x /= 128
		if x > 0 {
			b |= 0x80
		}
		out.WriteByte(b)
		if x == 0 {
			break
		}
	}
	out.Write(body)
	return out.Bytes()
}

func readMQTTPacket(r *bufio.Reader) (byte, []byte, error) {
	hdr, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	var mult, val int
	mult = 1
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		val += int(b&0x7F) * mult
		if (b & 0x80) == 0 {
			break
		}
		mult *= 128
		if mult > 128*128*128 {
			return 0, nil, errors.New("mqtt: malformed remaining length")
		}
	}
	body := make([]byte, val)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, err
	}
	return hdr, body, nil
}

// Command represents a validated opt-in Tier 1 HA command received over MQTT.
type Command struct {
	VehicleID int64
	Target    string // mode | temp | defrost | max_heat | max_cool | sentry
	Value     string
}

// CommandHandler processes an incoming allowlisted Tier 1 MQTT command.
type CommandHandler func(ctx context.Context, cmd Command) error

// MQTTBridge manages Home Assistant Auto-Discovery publishing, telemetry state
// emission, and strictly allowlisted Tier 1 command subscription.
type MQTTBridge struct {
	client *MQTTClient
	opts   DiscoveryOptions
	onCmd  CommandHandler
	ctx    context.Context

	mu         sync.Mutex
	discovered map[int64]bool
}

// NewMQTTBridge constructs a Home Assistant MQTT bridge.
func NewMQTTBridge(cfg MQTTConfig, opts DiscoveryOptions, onCmd CommandHandler) *MQTTBridge {
	b := &MQTTBridge{
		opts:       opts,
		onCmd:      onCmd,
		discovered: make(map[int64]bool),
	}
	b.client = NewMQTTClient(cfg, b.handleMessage)
	b.client.onReconnect = b.resetDiscovery
	return b
}

func (b *MQTTBridge) resetDiscovery() {
	b.mu.Lock()
	b.discovered = make(map[int64]bool)
	b.mu.Unlock()
}

func (b *MQTTBridge) registerOptInSubscriptions() {
	if b.opts.EnableClimateControl {
		b.client.addSubscription("mimate/vehicles/+/climate/set/+")
	}
	if b.opts.EnableSentryControl {
		b.client.addSubscription("mimate/vehicles/+/sentry/set")
	}
	if b.opts.EnableChargingControl {
		b.client.addSubscription("mimate/vehicles/+/charging/set/+")
	}
}

// Start connects to the broker and subscribes ONLY to explicitly opted-in Tier 1 topics.
func (b *MQTTBridge) Start(ctx context.Context) error {
	b.ctx = ctx
	if err := b.client.Dial(ctx); err != nil {
		return err
	}
	if b.opts.EnableClimateControl {
		if err := b.client.Subscribe("mimate/vehicles/+/climate/set/+"); err != nil {
			_ = b.client.Close()
			return err
		}
	}
	if b.opts.EnableSentryControl {
		if err := b.client.Subscribe("mimate/vehicles/+/sentry/set"); err != nil {
			_ = b.client.Close()
			return err
		}
	}
	if b.opts.EnableChargingControl {
		if err := b.client.Subscribe("mimate/vehicles/+/charging/set/+"); err != nil {
			_ = b.client.Close()
			return err
		}
	}
	return nil
}

// StartWithRetry pre-registers opt-in Tier 1 subscriptions and connects to the broker,
// keeping the bridge running with background exponential-backoff retries when the initial
// connection attempt fails (running=false only when the broker URL itself is invalid).
func (b *MQTTBridge) StartWithRetry(ctx context.Context) (connected bool, running bool, err error) {
	b.ctx = ctx
	b.registerOptInSubscriptions()
	if _, _, perr := parseBrokerAddr(b.client.cfg.Broker, b.client.cfg.UseTLS); perr != nil {
		return false, false, perr
	}
	connected, err = b.client.StartWithReconnect(ctx)
	return connected, true, err
}

// Close closes the underlying MQTT connection.
func (b *MQTTBridge) Close() error {
	return b.client.Close()
}

// PublishDiscovery emits all retained Home Assistant discovery configs for v.
func (b *MQTTBridge) PublishDiscovery(v VehicleMeta) error {
	for _, msg := range BuildDiscoveryConfigsWithOptions(v, b.opts) {
		raw, err := msgPayloadJSON(msg.Payload)
		if err != nil {
			return err
		}
		if err := b.client.Publish(msg.Topic, msg.Retain, raw); err != nil {
			return err
		}
	}
	return b.client.Publish(BaseTopic(v.ID)+"/availability", true, []byte("online"))
}

func (b *MQTTBridge) ensureDiscovered(v VehicleMeta) error {
	b.mu.Lock()
	already := b.discovered[v.ID]
	if !already {
		b.discovered[v.ID] = true
	}
	b.mu.Unlock()
	if already {
		return nil
	}
	if err := b.PublishDiscovery(v); err != nil {
		b.mu.Lock()
		delete(b.discovered, v.ID)
		b.mu.Unlock()
		return err
	}
	return nil
}

// PublishTelemetry publishes discovery configs once per vehicle, then emits live state topics.
func (b *MQTTBridge) PublishTelemetry(v VehicleMeta, snap provider.TelemetrySnapshot, collectorState, activity string) error {
	if err := b.ensureDiscovered(v); err != nil {
		return err
	}
	for _, msg := range BuildTelemetryMessages(v.ID, snap, collectorState, activity) {
		if err := b.client.Publish(msg.Topic, msg.Retain, msg.Payload); err != nil {
			return err
		}
	}
	return nil
}

// PublishCloudExtras publishes discovery configs once per vehicle, then emits cloud-extras
// sensors (maintenance, traffic quota, OTA, sentry events, wallbox monthly kWh) and optional
// decrypted overhead parking photo bytes.
func (b *MQTTBridge) PublishCloudExtras(v VehicleMeta, extras CloudExtrasPayload) error {
	if err := b.ensureDiscovered(v); err != nil {
		return err
	}
	for _, msg := range BuildCloudExtrasMessages(v.ID, extras) {
		if err := b.client.Publish(msg.Topic, msg.Retain, msg.Payload); err != nil {
			return err
		}
	}
	return nil
}

// PublishAuthStatus updates the Home Assistant account_auth_ok binary sensor
// and marks the collector state topic as AuthExpired when ok is false.
func (b *MQTTBridge) PublishAuthStatus(v VehicleMeta, ok bool) error {
	if err := b.ensureDiscovered(v); err != nil {
		return err
	}
	base := BaseTopic(v.ID)
	payload := []byte("ON")
	if !ok {
		payload = []byte("OFF")
	}
	if err := b.client.Publish(base+"/account_auth_ok", true, payload); err != nil {
		return err
	}
	if !ok {
		return b.client.Publish(base+"/state", true, []byte("AuthExpired"))
	}
	return nil
}

func (b *MQTTBridge) handleMessage(topic string, payload []byte) {
	if b.onCmd == nil {
		return
	}
	vid, target, ok := ParseCommandTopic(topic)
	if !ok {
		return
	}
	isClimate := target == "mode" || target == "temp" || target == "defrost" || target == "max_heat" || target == "max_cool"
	if isClimate && !b.opts.EnableClimateControl {
		return
	}
	if target == "sentry" && !b.opts.EnableSentryControl {
		return
	}
	isCharging := target == "charge_power" || target == "charge_current"
	if isCharging && !b.opts.EnableChargingControl {
		return
	}
	ctx := b.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	_ = b.onCmd(ctx, Command{
		VehicleID: vid,
		Target:    target,
		Value:     strings.TrimSpace(string(payload)),
	})
}

// ParseCommandTopic parses strictly allowlisted Tier 1 MQTT command topics.
func ParseCommandTopic(topic string) (vehicleID int64, target string, ok bool) {
	parts := strings.Split(topic, "/")
	if len(parts) < 5 || parts[0] != "mimate" || parts[1] != "vehicles" {
		return 0, "", false
	}
	vid, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || vid <= 0 {
		return 0, "", false
	}
	if len(parts) == 5 && parts[3] == "sentry" && parts[4] == "set" {
		return vid, "sentry", true
	}
	if len(parts) == 6 && parts[3] == "climate" && parts[4] == "set" {
		switch parts[5] {
		case "mode", "temp", "defrost", "max_heat", "max_cool":
			return vid, parts[5], true
		}
	}
	if len(parts) == 6 && parts[3] == "charging" && parts[4] == "set" {
		switch parts[5] {
		case "power":
			return vid, "charge_power", true
		case "current":
			return vid, "charge_current", true
		}
	}
	return 0, "", false
}

func msgPayloadJSON(m map[string]interface{}) ([]byte, error) {
	return json.Marshal(m)
}
