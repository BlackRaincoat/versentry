package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BlackRaincoat/versentry/internal/config"
	"github.com/BlackRaincoat/versentry/internal/health"
	"github.com/BlackRaincoat/versentry/internal/heartbeat"
	"github.com/BlackRaincoat/versentry/internal/model"
	"github.com/BlackRaincoat/versentry/internal/netutil"
	"github.com/BlackRaincoat/versentry/internal/notifier"
	"github.com/BlackRaincoat/versentry/internal/provider"
	"github.com/BlackRaincoat/versentry/internal/registry"
	"github.com/BlackRaincoat/versentry/internal/state"
	"github.com/robfig/cron/v3"
)

// publicRegistryHosts are well-known public registries registered automatically
// as anonymous oci instances. Config entries for the same host override these.
//
// index.docker.io is Docker Hub (go-containerregistry / imageref normalize
// bare names like "nginx" to index.docker.io/library/nginx).
var publicRegistryHosts = []string{
	"index.docker.io",
	"ghcr.io",
	"quay.io",
	"registry.gitlab.com",
}

type notifierSlot struct {
	id  string // config.NotifierIDs: name, else type / type#N
	typ string
	n   notifier.Notifier
}

// App wires plugins and the engine from configuration.
type App struct {
	engine    *Engine
	notifiers []notifierSlot
	log       *slog.Logger

	lastFailedNotifiers int // set by runPass (heartbeat: a failed channel = failed check)
}

type passMode struct {
	suppress    bool
	updateState bool
}

type runCoordinator struct {
	mu      sync.Mutex
	running bool
	pending *passMode
	log     *slog.Logger
}

func (rc *runCoordinator) begin() {
	rc.mu.Lock()
	rc.running = true
	rc.mu.Unlock()
}

func (rc *runCoordinator) tryQueue(mode passMode) bool {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if !rc.running {
		return false
	}
	rc.queuePending(mode)
	return true
}

func (rc *runCoordinator) end() *passMode {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	next := rc.pending
	rc.pending = nil
	if next == nil {
		rc.running = false
	}
	return next
}

func (rc *runCoordinator) queuePending(mode passMode) {
	if rc.pending == nil {
		rc.pending = &mode
		return
	}
	// SIGUSR2 (full check) overrides a queued SIGUSR1 (scheduled).
	if !mode.suppress && !mode.updateState {
		rc.pending = &mode
	}
}

// NewApp builds all plugins and the engine from cfg.
func NewApp(cfg *config.Config, log *slog.Logger) (*App, error) {
	if log == nil {
		log = slog.Default()
	}

	warnUnknownPluginKeys(cfg, log)

	prov, err := provider.New(cfg.Provider.Type, cfg.Provider.Config)
	if err != nil {
		return nil, fmt.Errorf("provider: %w", err)
	}

	regs, err := buildRegistries(cfg.Registries, cfg.RegistryProxy)
	if err != nil {
		return nil, err
	}
	if cfg.RegistryProxy != "" {
		log.Info("registry proxy enabled", "proxy", netutil.MaskProxyURL(cfg.RegistryProxy))
	}

	instanceName := config.ResolveInstanceName(cfg.InstanceName)
	log.Info("notification instance name", "instance", instanceName)

	ids, err := config.NotifierIDs(cfg.Notifiers)
	if err != nil {
		return nil, err
	}
	notifiers := make([]notifierSlot, 0, len(cfg.Notifiers))
	for i, nc := range cfg.Notifiers {
		pluginCfg := copyPluginConfig(nc.Config)
		pluginCfg["instance_name"] = instanceName
		n, err := notifier.New(nc.Type, pluginCfg)
		if err != nil {
			return nil, fmt.Errorf("notifier[%d]: %w", i, err)
		}
		notifiers = append(notifiers, notifierSlot{id: ids[i], typ: nc.Type, n: n})
	}

	configRules, err := NewConfigRuleResolver(cfg.Rules, log)
	if err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	// Central config rules first; container labels override them per field.
	rules := NewChainRuleResolver(configRules, NewLabelRuleResolver(log))

	exclude, dups, err := config.ExcludeContainerSet(cfg.ExcludeContainers)
	if err != nil {
		return nil, fmt.Errorf("exclude_containers: %w", err)
	}
	for _, name := range dups {
		log.Warn("duplicate name in exclude_containers", "name", name)
	}

	engine := NewEngine(prov, regs, cfg.Timeouts, log, rules, exclude)
	watch, watchDups, err := config.WatchContainerSet(cfg.WatchContainers)
	if err != nil {
		return nil, fmt.Errorf("watch_containers: %w", err)
	}
	for _, name := range watchDups {
		log.Warn("duplicate name in watch_containers", "name", name)
	}
	engine.SetWatchByDefault(cfg.WatchesByDefault())
	engine.SetWatchContainers(watch)
	switch {
	case !cfg.WatchesByDefault():
		log.Info("watch_by_default is false: only watch_containers and containers labeled versentry.watch=true are checked",
			"watch_containers", len(watch))
	case len(watch) > 0:
		log.Warn("watch_containers is ignored while watch_by_default is true (every container is already checked)")
	}
	engine.SetMinAge(cfg.MinAge.Duration)
	engine.SetIgnoreRebuilds(cfg.IgnoreRebuilds)
	if cfg.IgnoreRebuilds {
		log.Info("ignore_rebuilds enabled: digest updates without a version change are not reported")
	}
	if cfg.MinAge.Duration > 0 {
		log.Info("min_age enabled", "min_age", formatAge(cfg.MinAge.Duration))
	}

	return &App{
		engine:    engine,
		notifiers: notifiers,
		log:       log,
	}, nil
}

func copyPluginConfig(cfg map[string]any) map[string]any {
	out := make(map[string]any, len(cfg)+1)
	for k, v := range cfg {
		out[k] = v
	}
	return out
}

func (a *App) runHealthHeartbeat(ctx context.Context, configPath string, cfg *config.Config) {
	interval := health.HeartbeatInterval(cfg)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := health.Touch(configPath, cfg.StateFile); err != nil {
				a.log.Warn("health heartbeat failed", "error", err)
			}
		}
	}
}

// buildRegistries creates configured oci registries, then fills in anonymous
// public hosts that are not already covered by config (config wins on same host).
// globalProxy applies to every oci instance unless the entry sets its own proxy.
func buildRegistries(cfgs []config.PluginConfig, globalProxy string) ([]registry.Registry, error) {
	type entry struct {
		typ string
		idx int
		reg registry.Registry
	}

	entries := make([]entry, 0, len(cfgs)+len(publicRegistryHosts))
	seen := make(map[string]entry, len(cfgs)+len(publicRegistryHosts))

	for i, rc := range cfgs {
		reg, err := registry.New(rc.Type, withRegistryProxy(rc.Config, globalProxy))
		if err != nil {
			return nil, fmt.Errorf("registry[%d]: %w", i, err)
		}
		host := reg.Host()
		if prev, ok := seen[host]; ok {
			return nil, fmt.Errorf(
				"registry[%d] (%s) host %q conflicts with registry[%d] (%s)",
				i, rc.Type, host, prev.idx, prev.typ,
			)
		}
		e := entry{typ: rc.Type, idx: i, reg: reg}
		entries = append(entries, e)
		seen[host] = e
	}

	for _, host := range publicRegistryHosts {
		if _, ok := seen[host]; ok {
			continue
		}
		reg, err := registry.New("oci", withRegistryProxy(map[string]any{"host": host}, globalProxy))
		if err != nil {
			return nil, fmt.Errorf("builtin public registry %q: %w", host, err)
		}
		e := entry{typ: "oci", idx: -1, reg: reg}
		entries = append(entries, e)
		seen[host] = e
	}

	regs := make([]registry.Registry, 0, len(entries))
	for _, e := range entries {
		if e.idx >= 0 {
			regs = append(regs, e.reg)
		}
	}
	for _, e := range entries {
		if e.idx < 0 {
			regs = append(regs, e.reg)
		}
	}

	return regs, nil
}

func withRegistryProxy(cfg map[string]any, globalProxy string) map[string]any {
	if globalProxy == "" {
		return cfg
	}
	out := make(map[string]any, len(cfg)+1)
	for k, v := range cfg {
		out[k] = v
	}
	if _, ok := out["proxy"]; !ok {
		out["proxy"] = globalProxy
	}
	return out
}

func (a *App) notifyAll(ctx context.Context, batch []model.UpdateAvailable) bool {
	allOK := true
	for _, slot := range a.notifiers {
		if !a.deliver(ctx, slot, batch) {
			allOK = false
		}
	}
	return allOK
}

func (a *App) deliver(ctx context.Context, slot notifierSlot, batch []model.UpdateAvailable) bool {
	if err := slot.n.Notify(ctx, batch); err != nil {
		a.log.Error("notifier failed", "notifier", slot.label(), "error", err)
		return false
	}
	attrs := []any{"notifier", slot.label(), "updates", len(batch)}
	if n := countReminders(batch); n > 0 {
		attrs = append(attrs, "reminders", n)
	}
	a.log.Info("notifier delivered", attrs...)
	return true
}

// label is the notifier ID for logs (falls back to type for hand-built slots).
func (s notifierSlot) label() string {
	if s.id != "" {
		return s.id
	}
	return s.typ
}

func (a *App) notifierIDs() []string {
	ids := make([]string, len(a.notifiers))
	for i, slot := range a.notifiers {
		ids[i] = slot.label()
	}
	return ids
}

// runPass runs one detection pass and optionally filters/saves notification state.
// Scheduled passes (suppress + updateState) plan delivery per notifier: a
// notifier that failed keeps its updates for the next pass while the others
// are not sent duplicates. check / SIGUSR2 send everything to every notifier
// and leave state alone.
func (a *App) runPass(ctx context.Context, store *state.Store, mode passMode) error {
	a.lastFailedNotifiers = 0
	a.engine.setRecordFirstSeen(mode.updateState)
	updates, activeKeys, canPrune, err := a.engine.RunOnce(ctx)
	if err != nil {
		return err
	}

	if !mode.suppress {
		if len(updates) > 0 {
			a.engine.DescribeUpdates(ctx, updates)
			a.notifyAll(ctx, updates)
		}
		if mode.updateState {
			if store == nil {
				return fmt.Errorf("updateState requested without state store")
			}
			store.SetFirstSeen(a.engine.FirstSeen())
			if err := store.Finish(activeKeys, canPrune); err != nil {
				return fmt.Errorf("save state: %w", err)
			}
		}
		return nil
	}

	if store == nil {
		return fmt.Errorf("suppress requested without state store")
	}
	store.SetNotifiers(a.notifierIDs())
	plan := store.Plan(updates)
	if plan.Reminders > 0 {
		a.log.Info("reminders due", "reminders", plan.Reminders)
	}
	if plan.CatchUp > 0 {
		a.log.Info("re-sending to notifiers that missed earlier updates", "pairs", plan.CatchUp)
	}
	if plan.Suppressed > 0 {
		a.log.Info("notifications suppressed", "suppressed", plan.Suppressed)
	}

	failed := 0
	for _, slot := range a.notifiers {
		batch := plan.Batches[slot.label()]
		if len(batch) == 0 {
			continue
		}
		// Only updates actually being sent are described (registry lookups);
		// later batches reuse the pass cache.
		a.engine.DescribeUpdates(ctx, batch)
		if !a.deliver(ctx, slot, batch) {
			failed++
			continue
		}
		if mode.updateState {
			store.RecordDelivery(slot.label(), batch)
		}
	}
	a.lastFailedNotifiers = failed
	if failed > 0 {
		a.log.Info("failed notifiers will retry next pass; delivered ones are not re-sent", "failed", failed)
	}

	if mode.updateState {
		store.SetFirstSeen(a.engine.FirstSeen())
		if err := store.Finish(activeKeys, canPrune); err != nil {
			return fmt.Errorf("save state: %w", err)
		}
	}
	return nil
}

func countReminders(batch []model.UpdateAvailable) int {
	n := 0
	for _, u := range batch {
		if u.Reminder {
			n++
		}
	}
	return n
}

// heartbeatReport pings the external liveness monitor after a scheduled pass.
// A pass counts as failed when it returned an error or any notifier failed
// (updates would go unseen); registry skips are normal noise and stay "ok".
func (a *App) heartbeatReport(ctx context.Context, p *heartbeat.Pinger, passErr error) {
	if p == nil || ctx.Err() != nil {
		return // SIGTERM: not a failed check
	}
	st := a.engine.LastStats()
	summary := fmt.Sprintf("versentry: checked=%d up-to-date=%d updates=%d pending=%d skipped=%d excluded=%d failed_notifiers=%d",
		st.Checked, st.UpToDate, st.Updates, st.Pending, st.Skipped, st.Excluded, a.lastFailedNotifiers)
	if passErr != nil {
		summary = "versentry: check failed: " + passErr.Error()
	}
	p.Report(ctx, passErr == nil && a.lastFailedNotifiers == 0, summary)
}

// Check runs a single stateless pass (no state read/write) and exits.
func (a *App) Check(ctx context.Context) error {
	return a.runPass(ctx, nil, passMode{suppress: false, updateState: false})
}

// Run performs periodic checks until ctx is cancelled.
func (a *App) Run(ctx context.Context, cfg *config.Config, configPath, statePath string) error {
	// Only the active trigger: interval is ignored under schedule (and always
	// carries the 1h default), so logging both suggested it still applied.
	if cfg.Schedule != "" {
		a.log.Info("starting periodic checks", "schedule", cfg.Schedule, "state_file", statePath)
	} else {
		a.log.Info("starting periodic checks", "interval", cfg.Interval.Duration, "state_file", statePath)
	}

	store := state.Load(statePath, a.log)
	store.SetRemindAfter(cfg.RemindAfter.Duration)
	a.log.Info("notification state loaded", "path", statePath, "entries", store.EntryCount())
	a.engine.SetFirstSeen(store.FirstSeen())
	if cfg.RemindAfter.Duration > 0 {
		a.log.Info("remind_after enabled", "remind_after", formatAge(cfg.RemindAfter.Duration))
	}

	stampPath := health.ResolveStampPath(configPath, cfg.StateFile)
	if err := health.Touch(configPath, cfg.StateFile); err != nil {
		return fmt.Errorf("health stamp %s: %w", stampPath, err)
	}
	a.log.Info("health stamp updated", "path", stampPath)

	heartbeatCtx, stopHeartbeat := context.WithCancel(ctx)
	defer stopHeartbeat()
	go a.runHealthHeartbeat(heartbeatCtx, configPath, cfg)

	rawSchedule, stopSchedule, resetSchedule, err := newScheduleSource(cfg, a.log)
	if err != nil {
		return err
	}
	defer stopSchedule()
	jitterCtx, stopJitter := context.WithCancel(ctx)
	defer stopJitter()
	scheduleCh, skipJitter := jitterSchedule(jitterCtx, rawSchedule, cfg.Jitter.Duration, nil, a.log)
	if cfg.Jitter.Duration > 0 {
		a.log.Info("schedule jitter enabled", "jitter", cfg.Jitter.Duration)
	}

	sigUSR1 := make(chan os.Signal, 1)
	sigUSR2 := make(chan os.Signal, 1)
	signal.Notify(sigUSR1, syscall.SIGUSR1)
	signal.Notify(sigUSR2, syscall.SIGUSR2)
	defer signal.Stop(sigUSR1)
	defer signal.Stop(sigUSR2)

	pinger, err := heartbeat.New(cfg.Heartbeat, a.log)
	if err != nil {
		return err
	}
	if pinger != nil {
		a.log.Info("heartbeat enabled", "fail_url", cfg.Heartbeat.FailURL != "")
	}

	coord := &runCoordinator{log: a.log}
	scheduled := passMode{suppress: true, updateState: true}
	forceCheck := passMode{suppress: false, updateState: false}

	storeFor := func(mode passMode) *state.Store {
		if mode.suppress || mode.updateState {
			return store
		}
		return nil
	}

	runChecks := func(mode passMode) error {
		for {
			err := a.runPass(ctx, storeFor(mode), mode)
			if mode.suppress && mode.updateState { // scheduled / SIGUSR1 / initial
				a.heartbeatReport(ctx, pinger, err)
			}
			if err != nil {
				coord.mu.Lock()
				coord.running = false
				coord.pending = nil
				coord.mu.Unlock()
				return err
			}
			if err := health.Touch(configPath, cfg.StateFile); err != nil {
				a.log.Warn("health stamp update failed", "error", err)
			}
			next := coord.end()
			if next == nil {
				return nil
			}
			a.log.Info("running queued check",
				"suppress", next.suppress,
				"update_state", next.updateState,
			)
			mode = *next
		}
	}

	trigger := func(mode passMode, label string, resetAfter bool) error {
		if coord.tryQueue(mode) {
			coord.log.Debug("check already running, signal queued", "signal", label)
			return nil
		}
		coord.begin()
		a.log.Info(label)
		if err := runChecks(mode); err != nil {
			return err
		}
		if resetAfter {
			resetSchedule()
		}
		return nil
	}

	if state.MissingFile(statePath) {
		if err := trigger(scheduled, "initial check (no state file)", true); err != nil {
			return a.finishRun(ctx, err)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return a.finishRun(ctx, ctx.Err())
		case <-scheduleCh:
			if err := trigger(scheduled, "scheduled check", true); err != nil {
				return a.finishRun(ctx, err)
			}
		case <-sigUSR1:
			skipJitter() // the forced check replaces a pending jittered one
			if err := trigger(scheduled, "forced scheduled check (SIGUSR1)", true); err != nil {
				return a.finishRun(ctx, err)
			}
		case <-sigUSR2:
			if err := trigger(forceCheck, "forced full check (SIGUSR2)", false); err != nil {
				return a.finishRun(ctx, err)
			}
		}
	}
}

// finishRun treats context.Canceled as a clean exit when ctx itself was canceled
// (SIGINT/SIGTERM via signal.NotifyContext). Other errors pass through unchanged.
func (a *App) finishRun(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled) {
		a.log.Info("shutting down (signal received)")
		return nil
	}
	return err
}

func newScheduleSource(cfg *config.Config, log *slog.Logger) (<-chan time.Time, func(), func(), error) {
	if cfg.Schedule != "" {
		loc, err := cfg.ScheduleLocation()
		if err != nil {
			return nil, nil, nil, err
		}
		ch := make(chan time.Time, 1)
		sched := cron.New(cron.WithLocation(loc))
		_, err = sched.AddFunc(cfg.Schedule, func() {
			select {
			case ch <- time.Now():
			default:
			}
		})
		if err != nil {
			return nil, nil, nil, fmt.Errorf("schedule %q: %w", cfg.Schedule, err)
		}
		sched.Start()
		stop := func() { sched.Stop() }
		reset := func() {} // cron fires on wall-clock schedule
		log.Info("using cron schedule", "schedule", cfg.Schedule, "timezone", loc.String())
		return ch, stop, reset, nil
	}

	interval := cfg.Interval.Duration
	ticker := time.NewTicker(interval)
	stop := func() { ticker.Stop() }
	reset := func() { ticker.Reset(interval) }
	log.Info("using interval schedule", "interval", interval)
	return ticker.C, stop, reset, nil
}

// warnUnknownPluginKeys reports keys beside type / name / config in plugin
// entries: `- type: ntfy` followed by `url:` instead of `config: {url: …}` is
// otherwise silently dropped and surfaces later as "url is required".
func warnUnknownPluginKeys(cfg *config.Config, log *slog.Logger) {
	warn := func(section string, p config.PluginConfig) {
		if len(p.UnknownKeys) == 0 {
			return
		}
		log.Warn("unknown keys in config entry ignored; plugin settings go under config:",
			"section", section, "type", p.Type, "keys", strings.Join(p.UnknownKeys, ","))
	}
	warn("provider", cfg.Provider)
	for i, r := range cfg.Registries {
		warn(fmt.Sprintf("registries[%d]", i), r)
	}
	for i, n := range cfg.Notifiers {
		warn(fmt.Sprintf("notifiers[%d]", i), n)
	}
}
