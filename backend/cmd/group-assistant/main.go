package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "github.com/chenhg5/cc-connect/agent/codex"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/groupassistant"
	_ "github.com/chenhg5/cc-connect/platform/wecom"
)

type settings struct {
	groupassistant.Config
	DataDir     string
	QQ          *qqSettings        `json:",omitempty"`
	Application *appSettings       `json:",omitempty"`
	WeComChat   *wecomChatSettings `json:",omitempty"`
}

func readConfig(name string) (settings, error) {
	var cfg settings
	f, e := os.Open(name)
	if e != nil {
		return cfg, e
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 64<<10))
	d.DisallowUnknownFields()
	if e = d.Decode(&cfg); e != nil {
		return cfg, e
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return cfg, fmt.Errorf("configuration must contain one JSON object")
	}
	if cfg.Agent == "agy" && cfg.WindowsSandbox != "appcontainer" {
		return cfg, fmt.Errorf("AGY requires Windows AppContainer")
	}
	if cfg.Agent != "agy" && cfg.WindowsSandbox != "mxc" {
		return cfg, fmt.Errorf("group execution requires explicit MXC; legacy system-changing sandbox setup is not allowed")
	}
	if len(cfg.Model) > 200 || strings.ContainsAny(cfg.Model, " \t\r\n\x00") || len(cfg.Prompt) > 32000 || strings.ContainsRune(cfg.Prompt, 0) {
		return cfg, fmt.Errorf("invalid bot model or prompt")
	}
	if cfg.Effort != "" && cfg.Effort != "none" && cfg.Effort != "minimal" && cfg.Effort != "low" && cfg.Effort != "medium" &&
		cfg.Effort != "high" && cfg.Effort != "xhigh" && !(cfg.Agent == "agy" && (cfg.Effort == "extra" || cfg.Effort == "max")) {
		return cfg, fmt.Errorf("invalid bot reasoning effort")
	}
	if cfg.Agent != "" && cfg.Agent != "codex" && cfg.Agent != "claude" && cfg.Agent != "agy" {
		return cfg, fmt.Errorf("invalid Agent selection")
	}
	if err := validateQQSettings(cfg.QQ); err != nil {
		return cfg, err
	}
	if err := validateConnectionRoster(cfg); err != nil {
		return cfg, err
	}
	if cfg.Platform != "" && cfg.Platform != "wecom" {
		cfg.WeComChat = nil
	}
	if err := cfg.WeComChat.validate(); err != nil {
		return cfg, err
	}
	if cfg.StateDir == "" {
		cfg.StateDir = filepath.Join(filepath.Dir(cfg.DataDir), "state")
	}
	if cfg.Timezone == "" {
		cfg.Timezone = "America/Tijuana"
	}
	if _, err := time.LoadLocation(cfg.Timezone); err != nil {
		return cfg, fmt.Errorf("invalid display timezone")
	}
	paths := []*string{&cfg.DataDir, &cfg.WorkDir, &cfg.StateDir}
	if cfg.Agent == "agy" {
		paths = append(paths, &cfg.AGYCommand)
	} else {
		paths = append(paths, &cfg.CodexHome, &cfg.CodexCommand)
	}
	for _, p := range paths {
		if !filepath.IsAbs(*p) {
			return cfg, fmt.Errorf("configuration paths must be absolute")
		}
	}
	// Resolve existing links before comparing grants. A tool-directory alias
	// must not expose the persistent store through a second spelling.
	for i := range cfg.ToolRoots {
		paths = append(paths, &cfg.ToolRoots[i])
	}
	if cfg.AutomaticRoutine {
		paths = append(paths, &cfg.SoftwareDir)
		for _, p := range []*string{&cfg.PythonCommand, &cfg.NodeCommand, &cfg.NpmCLI} {
			if *p != "" {
				paths = append(paths, p)
			}
		}
	}
	for _, p := range paths {
		resolved, e := resolveCandidate(*p)
		if e != nil {
			return cfg, e
		}
		*p = resolved
	}
	if cfg.Agent != "agy" && cfg.CodexStateDir != "" {
		resolved, err := resolveCandidate(cfg.CodexStateDir)
		if err != nil || !strings.EqualFold(filepath.Clean(resolved), filepath.Join(cfg.StateDir, "codex")) {
			return cfg, fmt.Errorf("native state must belong to this bot")
		}
		cfg.CodexStateDir = resolved
	}
	if strings.TrimSpace(cfg.Owner) == "" || len(cfg.Owner) > 250 || strings.ContainsAny(cfg.Owner, "\x00\r\n") || strings.HasPrefix(cfg.Owner, "YOUR_") || len(cfg.Groups) > 16 {
		return cfg, fmt.Errorf("configure actual owner and group IDs")
	}
	seenGroups := map[string]bool{}
	for _, g := range cfg.Groups {
		if strings.TrimSpace(g) == "" || len(g) > 256 || strings.ContainsAny(g, "\x00\r\n") || seenGroups[g] || strings.HasPrefix(g, "YOUR_") {
			return cfg, fmt.Errorf("configure actual group IDs")
		}
		seenGroups[g] = true
	}
	if err := groupassistant.ValidateMembers(cfg.Owner, cfg.Groups, cfg.Members); err != nil {
		return cfg, fmt.Errorf("invalid per-group member enrollment")
	}
	protected := []string{cfg.DataDir, cfg.WorkDir}
	if cfg.Agent != "agy" {
		protected = append(protected, cfg.CodexHome)
	}
	for i, path := range protected {
		for _, other := range protected[i+1:] {
			if overlaps(path, other) {
				return cfg, fmt.Errorf("data, workspace and login directories must be separate")
			}
		}
	}
	for _, path := range protected {
		if overlaps(path, cfg.StateDir) {
			return cfg, fmt.Errorf("chat state must be separate from files, workspaces and credentials")
		}
	}
	protected = append(protected, cfg.StateDir)
	if cfg.AutomaticRoutine {
		for _, p := range protected {
			if overlaps(p, cfg.SoftwareDir) {
				return cfg, fmt.Errorf("managed software must be separate from files, temporary work and credentials")
			}
		}
		protected = append(protected, cfg.SoftwareDir)
		for _, command := range []string{cfg.PythonCommand, cfg.NodeCommand, cfg.NpmCLI} {
			if command == "" {
				continue
			}
			inside := false
			for _, tool := range cfg.ToolRoots {
				rel, err := filepath.Rel(tool, command)
				inside = inside || err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
			}
			if !inside {
				return cfg, fmt.Errorf("package tools must be within configured read-only tool roots")
			}
			if info, err := os.Stat(command); err != nil || !info.Mode().IsRegular() {
				return cfg, fmt.Errorf("configured package tool is unavailable")
			}
		}
	}
	for _, tool := range cfg.ToolRoots {
		for _, p := range protected {
			if overlaps(tool, p) {
				return cfg, fmt.Errorf("tool roots must not overlap member data, workspaces or Codex credentials")
			}
		}
	}
	if cfg.Agent == "claude" {
		if _, err := validateClaudeConnection(cfg.ClaudeCommand, cfg.ClaudeProfile); err != nil {
			return cfg, err
		}
		for _, setting := range []string{cfg.ClaudeCommand, cfg.ClaudeProfile} {
			if setting == "" {
				continue
			}
			for _, p := range protected {
				if overlaps(setting, p) {
					return cfg, fmt.Errorf("Claude settings must be separate from bot files, workspaces and credentials")
				}
			}
		}
		for _, tool := range cfg.ToolRoots {
			if cfg.ClaudeProfile != "" && overlaps(tool, cfg.ClaudeProfile) {
				return cfg, fmt.Errorf("Claude credentials must be outside tool roots")
			}
		}
	}
	if cfg.Agent == "agy" {
		if info, err := os.Stat(cfg.AGYCommand); err != nil || !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(cfg.AGYCommand), ".exe") {
			return cfg, fmt.Errorf("AGY executable is unavailable")
		}
		for _, path := range protected {
			if overlaps(path, cfg.AGYCommand) {
				return cfg, fmt.Errorf("AGY executable must be outside bot files and workspaces")
			}
		}
		return cfg, nil
	}
	if _, e := groupassistant.BoundaryArgs(cfg.WorkDir, filepath.Join(cfg.WorkDir, "public"), cfg.CodexHome, cfg.ToolRoots, cfg.AllowedHosts, false); e != nil {
		return cfg, fmt.Errorf("invalid boundary configuration: %w", e)
	}
	personalHome := os.Getenv("CODEX_HOME")
	if personalHome == "" {
		if h, e := os.UserHomeDir(); e == nil {
			personalHome = filepath.Join(h, ".codex")
		}
	}
	if personalHome != "" {
		personalHome, e = resolveCandidate(personalHome)
		if e != nil {
			return cfg, e
		}
	}
	if personalHome != "" && overlaps(personalHome, cfg.CodexHome) {
		return cfg, fmt.Errorf("use a separate Codex home for the group, outside the personal Codex home")
	}
	return cfg, nil
}

func resolveCandidate(name string) (string, error) {
	if !filepath.IsAbs(name) {
		return "", fmt.Errorf("configuration paths must be absolute")
	}
	name = filepath.Clean(name)
	var missing []string
	for {
		_, e := os.Lstat(name)
		if e == nil {
			real, e := filepath.EvalSymlinks(name)
			if e != nil {
				return "", e
			}
			for i := len(missing) - 1; i >= 0; i-- {
				real = filepath.Join(real, missing[i])
			}
			return real, nil
		}
		if !os.IsNotExist(e) {
			return "", e
		}
		parent := filepath.Dir(name)
		if parent == name {
			return "", e
		}
		missing = append(missing, filepath.Base(name))
		name = parent
	}
}
func overlaps(a, b string) bool {
	inside := func(parent, child string) bool {
		r, e := filepath.Rel(parent, child)
		return e == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
	}
	return inside(a, b) || inside(b, a)
}
func run() error {
	_ = os.Unsetenv("TONGXU_SMALLTALK_API_KEY")
	configPath := flag.String("config", "config.group-assistant.json", "Group assistant JSON configuration")
	check := flag.Bool("check", false, "Validate configuration without connecting, executing commands or modifying runtime files")
	nativeCheck := flag.Bool("check-native", false, "Check native permission handshake in an isolated temporary home; no WeCom, login or model turn")
	agyCheck := flag.String("check-agy", "", "Check an installed AGY executable for ACP v1 and session loading; no login or model turn")
	agyTaskCheck := flag.String("check-agy-task", "", "Run two synthetic AGY turns to check the workspace broker and continuation")
	agyToolRelay := flag.Bool("agy-tool-relay", false, "Internal stdio MCP relay for an isolated AGY task")
	claudeCheck := flag.String("check-claude-profile", "", "Validate the external Claude profile; no model call")
	claudeCommand := flag.String("claude-command", "", "Existing Claude executable for local validation")
	probe := flag.Bool("probe-wecom", false, "Test WeCom connection and discover IDs without Codex, runtime configuration or workspace access")
	qqProbe := flag.Bool("probe-qq", false, "Discover official QQ group/member OpenIDs without Codex, settings or workspace access")
	appProbe := flag.String("probe-app", "", "Discover feishu/dingtalk group and member IDs without Codex or workspace access")
	bindProbe := flag.String("bind-platform", "", "Capture one first-time bot binding from an authenticated group message")
	ownerTest := flag.Bool("acceptance-owner-only", false, "Run a controlled acceptance session for the configured owner only; does not enable general group work")
	operatorPath := flag.String("operator-settings", "", "Local operator settings for live membership management")
	deliveryLogPath := flag.String("delivery-log", "", "Append sanitized delivery diagnostics to this local file")
	manage := flag.Bool("manage-local", false, "Read one bounded local management request from stdin; never connects to WeCom")
	chatGroups := flag.Bool("wecom-chat-groups", false, "List group metadata using an explicitly authorized WeCom CLI")
	chatModels := flag.Bool("wecom-chat-models", false, "List models from the configured assistant connection")
	checkLocal := flag.Bool("check-local-client", false, "Check the existing trusted local Windows token boundary; no settings, login or platform access")
	flag.Parse()
	if (*agyCheck != "" || *agyTaskCheck != "" || *agyToolRelay) && (*claudeCheck != "" || *claudeCommand != "") {
		return fmt.Errorf("choose one mode")
	}
	if *claudeCheck != "" || *claudeCommand != "" {
		_, err := validateClaudeConnection(*claudeCommand, *claudeCheck)
		return err
	}
	modeCount := 0
	for _, enabled := range []bool{*check, *nativeCheck, *agyCheck != "", *agyTaskCheck != "", *agyToolRelay, *probe, *qqProbe, *appProbe != "", *bindProbe != "", *ownerTest, *manage, *checkLocal, *chatGroups, *chatModels} {
		if enabled {
			modeCount++
		}
	}
	if modeCount > 1 {
		return fmt.Errorf("choose one mode")
	}
	if *chatGroups {
		return wecomChatGroups(context.Background(), os.Stdin, os.Stdout)
	}
	if *chatModels {
		return wecomModelCatalog(context.Background(), os.Stdin, os.Stdout)
	}
	if *agyToolRelay {
		return groupassistant.RunAGYToolRelay(context.Background(), os.Stdin, os.Stdout, os.Getenv(groupassistant.AGYToolHostEnv), os.Getenv(groupassistant.AGYToolKeyEnv))
	}
	if *agyTaskCheck != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if err := groupassistant.CheckAGYTask(ctx, *agyTaskCheck); err != nil {
			return err
		}
		fmt.Println("AGY synthetic task, outside read denial and continuation passed.")
		return nil
	}
	if *agyCheck != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := groupassistant.CheckAGYProtocol(ctx, *agyCheck); err != nil {
			return err
		}
		fmt.Println("AGY ACP v1 initialize passed; session loading advertised.")
		return nil
	}
	if *checkLocal {
		return operatorLocalTrusted()
	}
	if *manage {
		return runManagement(*operatorPath)
	}
	if *bindProbe != "" {
		// Some SDK loggers use stdout. This process reserves it for one JSON response.
		output := os.Stdout
		os.Stdout = os.Stderr
		return runBindingProbe(*bindProbe, output)
	}
	if *qqProbe {
		return runQQProbe()
	}
	if *appProbe != "" {
		return runAppProbe(*appProbe)
	}
	if *operatorPath != "" && !*check && !*probe && !*nativeCheck {
		if !filepath.IsAbs(*operatorPath) {
			return fmt.Errorf("operator path must be absolute")
		}
		release, err := operatorLock(filepath.Join(filepath.Dir(*operatorPath), "service.lock"))
		if err != nil {
			return fmt.Errorf("local service lock unavailable")
		}
		defer release()
	}
	if *probe {
		return runWecomProbe()
	}
	cfg, e := readConfig(*configPath)
	if e != nil {
		return e
	}
	if *ownerTest {
		cfg.OwnerOnly = true
	}
	var activeRunner interface {
		groupassistant.Runner
		Ready() error
	}
	if cfg.Agent == "agy" {
		if *check {
			fmt.Println("AGY configuration validated.")
			return nil
		}
		runner := groupassistant.NewAGYRunner(cfg.AGYCommand, cfg.StateDir, groupassistant.GroupSettings{Model: cfg.Model, Effort: cfg.Effort})
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		err := runner.CheckStartup(ctx)
		cancel()
		if err != nil {
			return fmt.Errorf("AGY startup failed: %w", err)
		}
		if *nativeCheck {
			fmt.Println("AGY login, ACP and Windows workspace startup checks passed.")
			return nil
		}
		activeRunner = runner
	} else {
		runner := &groupassistant.NativeRunner{Command: cfg.CodexCommand, Home: cfg.CodexHome, WindowsSandbox: cfg.WindowsSandbox,
			Model: "", ToolRoots: cfg.ToolRoots, Hosts: cfg.AllowedHosts, Verified: cfg.BoundaryVerified || *ownerTest, Admin: groupassistant.MemberPrincipal(cfg.Owner), AutomaticRoutine: cfg.AutomaticRoutine}
		if _, e = os.Stat(cfg.CodexCommand); e != nil {
			return fmt.Errorf("Codex executable: %w", e)
		}
		if *check {
			fmt.Printf("Configuration validated. BoundaryVerified=%t is an operator flag; live boundary and platform acceptance tests remain required.\n", cfg.BoundaryVerified)
			return nil
		}
		var claudeProfile groupassistant.ClaudeProfile
		if cfg.Agent == "claude" {
			claudeProfile, e = loadClaudeConnection(cfg.Config, cfg.DataDir)
			if e != nil {
				return e
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := groupassistant.CheckClaudeStartup(ctx, cfg.ClaudeCommand, cfg.CodexCommand, filepath.Dir(*configPath))
			cancel()
			if err != nil {
				return fmt.Errorf("Claude local CLI or Windows isolation startup check failed: %w", err)
			}
			if *nativeCheck {
				fmt.Println("Claude local CLI and Windows isolation check passed.")
				return nil
			}
		}
		if *nativeCheck {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if e := checkNativeCommand(ctx, cfg.CodexCommand, filepath.Dir(*configPath)); e != nil {
				return fmt.Errorf("native compatibility/permission handshake or cleanup failed; no group connection")
			}
			fmt.Println("Native permission handshake and cleanup confirmed; no group connection or model turn.")
			return nil
		}
		userHome, e := os.UserHomeDir()
		if e != nil {
			return fmt.Errorf("cannot resolve local user home")
		}
		personalHome := os.Getenv("CODEX_HOME")
		if personalHome == "" {
			personalHome = filepath.Join(userHome, ".codex")
		}
		personalHome, e = resolveCandidate(personalHome)
		if e != nil {
			return e
		}
		if cfg.Agent != "claude" {
			e = applyLocalCodexDefaults(cfg, runner, personalHome, userHome)
		}
		if e != nil {
			return e
		}
		// Explicit bot defaults override inherited local defaults. Group selections
		// remain the final override in NativeRunner.agentOptions.
		if cfg.Model != "" {
			runner.Model = cfg.Model
			runner.Effort = cfg.Effort
		}
		if cfg.Effort != "" {
			runner.Effort = cfg.Effort
		}
		if cfg.CodexStateDir != "" {
			if e = os.MkdirAll(cfg.CodexStateDir, 0700); e != nil {
				return e
			}
			runner.StateHome = cfg.CodexStateDir
		}
		activeRunner = runner
		if cfg.Agent == "claude" {
			activeRunner = groupassistant.NewClaudeRunner(cfg.Config, claudeProfile, cfg.StateDir, true)
		}
	}
	if e = activeRunner.Ready(); e != nil {
		return e
	}
	if *ownerTest {
		slog.Info("owner-only acceptance mode; general group work remains disabled")
	}
	store, e := groupassistant.NewStore(cfg.DataDir, groupassistant.MemberPrincipal(cfg.Owner))
	if e != nil {
		return e
	}
	defer store.Close()
	// Reserve the owner slot before any group members register.
	for _, g := range cfg.Groups {
		if _, e = store.List(groupassistant.Identity{Group: g, User: groupassistant.MemberPrincipal(cfg.Owner)}, "mine"); e != nil {
			return e
		}
	}
	if *operatorPath != "" {
		raw, _, owner, _, err := readOperator(*operatorPath)
		if err != nil || owner != cfg.Owner {
			return fmt.Errorf("operator settings unavailable or owner mismatch")
		}
		if cfg.TaskLimits, err = readTaskLimits(raw); err != nil {
			return fmt.Errorf("invalid operator task limits")
		}
	}
	service, e := groupassistant.NewService(cfg.Config, store, activeRunner)
	if e != nil {
		return e
	}
	defer service.Close()
	p, e := newConnections(cfg)
	if e != nil {
		return e
	}
	deliveryLogger := slog.Default()
	if deliveryLog := openDeliveryLog(*deliveryLogPath); deliveryLog != nil {
		defer deliveryLog.Close()
		deliveryLogger = slog.New(slog.NewTextHandler(deliveryLog, nil))
	}
	service.SetWaitingNotifier(func(ctx context.Context, msg *core.Message, text string) {
		if err := p.(*connectionSet).sendForMessage(ctx, msg, text); err != nil {
			logDeliveryFailure(deliveryLogger, msg.Platform, "waiting_notice", err)
		}
	})
	var approvalFollowups sync.Map
	service.SetApprovalNotifier(func(ctx context.Context, msg *core.Message, text string) error {
		approvalFollowups.Store(msg, true)
		err := p.(*connectionSet).sendForMessage(ctx, msg, text)
		if err != nil {
			logDeliveryFailure(deliveryLogger, msg.Platform, "approval", err)
		}
		return err
	})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var calls sync.WaitGroup
	var callbackMu sync.Mutex
	accepting := true
	callbackActive := 0
	chatProgress := &wecomChatProgress{}
	if *operatorPath != "" {
		manager := &operatorManager{path: *operatorPath, service: service, owner: cfg.Owner, shutdown: stop, started: time.Now().UTC(), wecomChat: chatProgress}
		manager.sealUpdate = func() bool {
			callbackMu.Lock()
			defer callbackMu.Unlock()
			if callbackActive != 0 {
				return false
			}
			accepting = false
			return true
		}
		if reporter, ok := p.(interface{ ConnectionStatus() (string, time.Time) }); ok {
			manager.platform = reporter
		}
		closePipe, err := startOperatorPipe(ctx, *operatorPath, manager)
		if err != nil {
			return fmt.Errorf("local management unavailable")
		}
		defer closePipe()
	}
	handleMessage := func(ctx context.Context, platform core.Platform, msg *core.Message) {
		callbackMu.Lock()
		if !accepting || msg == nil {
			callbackMu.Unlock()
			return
		}
		calls.Add(1)
		callbackActive++
		callbackMu.Unlock()
		defer func() {
			callbackMu.Lock()
			callbackActive--
			callbackMu.Unlock()
			calls.Done()
		}()
		if cfg.QQ != nil && cfg.QQ.Discovery && platform.Name() == "qq" && strings.TrimSpace(msg.Content) == "/whoami" {
			// Identity discovery never grants enrollment or calls the model/store.
			if reply := wecomProbeReply(msg); reply != "" {
				if err := platform.Reply(ctx, msg.ReplyCtx, reply); err != nil {
					logDeliveryFailure(deliveryLogger, platform.Name(), "identity", err)
				}
			}
			return
		}
		response := service.Handle(ctx, msg)
		_, needsFollowup := approvalFollowups.LoadAndDelete(msg)
		if response.Text != "" {
			if e := sendGroupReply(ctx, platform, msg.ReplyCtx, response.Text, needsFollowup || response.Followup); e != nil {
				logDeliveryFailure(deliveryLogger, platform.Name(), "text", e)
			}
		}
		sender, ok := platform.(core.FileSender)
		if !ok && len(response.Files) > 0 {
			logDeliveryFailure(deliveryLogger, platform.Name(), "unsupported_file", nil)
			return
		}
		failedFiles := false
		oversizeFiles := false
		for _, f := range response.Files {
			if platform.Name() == "qq" && len(f.Data) > groupassistant.MaxFileBytes {
				oversizeFiles = true
				continue
			}
			if e := sender.SendFile(ctx, msg.ReplyCtx, core.FileAttachment{FileName: filepath.Base(f.Ref.Name), Data: f.Data}); e != nil {
				logDeliveryFailure(deliveryLogger, platform.Name(), "file", e)
				failedFiles = true
			}
		}
		if oversizeFiles {
			if e := sendGroupReply(ctx, platform, msg.ReplyCtx, service.T(core.MsgGroupFileDeliverySize), true); e != nil {
				logDeliveryFailure(deliveryLogger, platform.Name(), "file_failure_notice", e)
			}
		}
		if failedFiles {
			if e := sendGroupReply(ctx, platform, msg.ReplyCtx, service.T(core.MsgGroupFileDeliveryFailed), true); e != nil {
				logDeliveryFailure(deliveryLogger, platform.Name(), "file_failure_notice", e)
			}
		}
	}
	mediaPlatform, ok := p.(core.InboundMediaConfigurer)
	if !ok {
		return fmt.Errorf("platform cannot enforce pre-download admission")
	}
	mediaPlatform.SetInboundMediaGuard(service, handleMessage)
	if e = p.Start(func(platform core.Platform, msg *core.Message) { handleMessage(ctx, platform, msg) }); e != nil {
		stop()
		callbackMu.Lock()
		accepting = false
		callbackMu.Unlock()
		calls.Wait()
		return e
	}
	chatRunner, _ := activeRunner.(groupassistant.TextDraftRunner)
	waitForWeComChat := startWeComChat(ctx, cfg, service, p.(*connectionSet), deliveryLogger, chatRunner, chatProgress)
	<-ctx.Done()
	waitForWeComChat()
	callbackMu.Lock()
	accepting = false
	callbackMu.Unlock()
	stopErr := p.Stop()
	calls.Wait()
	return stopErr
}
func main() {
	if e := run(); e != nil {
		slog.Error("group assistant stopped", "error", e)
		os.Exit(1)
	}
}
