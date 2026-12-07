using System.Security.Cryptography;
using System.Text.Json.Nodes;
using System.Windows;
using System.Windows.Controls;
using Microsoft.Win32;

namespace Tongxu.Desktop;

public sealed class ConfigurationWindow : Window
{
    public JsonObject? Request
    {
        get; private set;
    }
    public JsonNode? SavedReply
    {
        get; private set;
    }
    public ConfigurationWindow(LocalClient client, JsonNode settings, bool paths)
    {
        Title = paths ? Localization.T("编辑服务目录") : Localization.T("连接配置");
        Width = 780;
        Height = 680;
        MinWidth = 620;
        MinHeight = 460;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        var layout = new Grid { Margin = new Thickness(28) };
        layout.RowDefinitions.Add(new()
        {
            Height = new GridLength(1, GridUnitType.Star)
        });
        layout.RowDefinitions.Add(new()
        {
            Height = GridLength.Auto
        });
        Content = layout;
        var form = new StackPanel();
        layout.Children.Add(new ScrollViewer { Content = form, VerticalScrollBarVisibility = ScrollBarVisibility.Auto });
        form.Children.Add(new TextBlock { Text = Title, FontSize = 24, FontWeight = FontWeights.SemiBold, Margin = new Thickness(0, 0, 0, 16) });
        var inputs = new Dictionary<string, TextBox>();
        TextBox Add(string label, string value = "")
        {
            form.Children.Add(new TextBlock { Text = label, Margin = new Thickness(0, 14, 0, 7) });
            var t = new TextBox { Text = value };
            form.Children.Add(t);
            return t;
        }
        TextBox? bot = null, owner = null, first = null;
        PasswordBox? secret = null;
        TextBox? model = null, prompt = null;
        ComboBox? effort = null, engine = null;
        TextBox? otherWeComGroups = null;
        WeComChatEditor? weComContext = null;
        string[] OtherWeComGroups() => (otherWeComGroups?.Text ?? "")
            .Split(['\r', '\n'], StringSplitOptions.TrimEntries | StringSplitOptions.RemoveEmptyEntries);
        bool isQQ = settings.S("Platform") == "qq";
        string platform = settings.S("Platform");
        bool isApp = platform is "feishu" or "dingtalk";
        TextBox? appID = null, robotCode = null;
        TextBox? qqApp = null, agyPath = null;
        CheckBox? discovery = null;
        bool loggingIn = false;
        if (paths)
        {
            form.Children.Add(new TextBlock { Text = Localization.T("保存后下次启动生效。不搬迁、复制或删除原目录中的资料；所有路径由现有后端校验。"), TextWrapping = TextWrapping.Wrap });
            foreach (var (key, label) in new[] { ("DataDir", Localization.T("文档目录")), ("WorkDir", Localization.T("任务临时目录")), ("SoftwareDir", Localization.T("用户依赖目录")), ("StateDir", Localization.T("会话状态目录")), ("CodexHome", Localization.T("专用 Codex 登录目录")), ("CodexCommand", Localization.T("Codex CLI 程序")) })
            {
                if (key is "CodexHome" or "CodexCommand") continue;
                var input = Add(label, settings["Paths"].S(key));
                inputs[key] = input;
                var choose = new Button { Content = Localization.T("选择…"), HorizontalAlignment = HorizontalAlignment.Left, Margin = new Thickness(0, 6, 0, 0) };
                choose.Click += (_, _) => { if (key == "CodexCommand") { var p = new OpenFileDialog { Filter = Localization.T("原生程序|*.exe") }; if (p.ShowDialog(this) == true) input.Text = p.FileName; } else { var p = new OpenFolderDialog { Title = label }; if (p.ShowDialog(this) == true) input.Text = p.FolderName; } };
                form.Children.Add(choose);
            }
            form.Children.Add(new TextBlock { Text = Localization.T("各机器人的数据目录分别保存。程序路径在共享设置中配置。"), TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 14, 0, 7) });
        }
        else
        {
            form.Children.Add(new TextBlock { Text = Localization.T("消息平台"), Margin = new Thickness(0, 14, 0, 7) });
            form.Children.Add(MainWindow.AdapterChoice(platform, ViewRow.PlatformName(platform)));
            form.Children.Add(new TextBlock { Text = "Agent", Margin = new Thickness(0, 14, 0, 7) });
            engine = new ComboBox { ItemsSource = new[] { "Codex CLI", "Claude Code", "Antigravity (AGY)" }, SelectedIndex = settings.S("Agent") switch { "claude" => 1, "agy" => 2, _ => 0 } };
            form.Children.Add(engine);
            var claudeNotice = new TextBlock { Text = Localization.T("使用 Claude Code 已配置的模型。"), TextWrapping = TextWrapping.Wrap };
            form.Children.Add(claudeNotice);
            var agyOptions = new StackPanel();
            agyOptions.Children.Add(new TextBlock { Text = Localization.T("先在本机 agy 登录自己的 Google 账号。"), TextWrapping = TextWrapping.Wrap });
            agyOptions.Children.Add(new TextBlock { Text = Localization.T("AGY 程序（留空自动查找）"), Margin = new Thickness(0, 12, 0, 5) });
            var agyPathInput = new TextBox { Text = settings["AgentSettings"].S("AGYCommand") };
            agyPath = agyPathInput;
            agyOptions.Children.Add(agyPathInput);
            var chooseAgy = new Button { Content = Localization.T("选择…"), HorizontalAlignment = HorizontalAlignment.Left, Margin = new Thickness(0, 6, 0, 0) };
            chooseAgy.Click += (_, _) => { var picker = new OpenFileDialog { Filter = Localization.T("原生程序|*.exe") }; if (picker.ShowDialog(this) == true) agyPathInput.Text = picker.FileName; };
            agyOptions.Children.Add(chooseAgy);
            var agyOptionsHost = new Border { Name = "AgyOptions", Child = agyOptions };
            form.Children.Add(agyOptionsHost);
            form.Children.Add(new TextBlock { Text = Localization.F($"管理员：{settings.S("Owner")}\n已保存机器人 ID：{settings.S("BotIDMasked")}\n现有凭据不会读取到普通界面。以下字段留空表示保留。"), TextWrapping = TextWrapping.Wrap });
            if (isQQ)
            {
                qqApp = Add(Localization.T("QQ AppID"), settings["QQ"].S("AppID"));
                if (settings.S("Version") != "") qqApp.IsReadOnly = true;
                form.Children.Add(new TextBlock { Text = Localization.T("AppSecret（留空保留已保存值）"), Margin = new Thickness(0, 16, 0, 8) });
                secret = new PasswordBox(); form.Children.Add(secret);
                form.Children.Add(new TextBlock { Text = Localization.T("在 QQ 开放平台启用 WebSocket。"), TextWrapping = TextWrapping.Wrap });
                discovery = new CheckBox { Content = Localization.T("允许未登记群查询 /whoami（仅显示身份，不授权执行）"), Foreground = Theme.Get("Ink"), IsChecked = settings.S("Version") == "" || settings["QQ"].B("Discovery"), Margin = new Thickness(0,16,0,8) };
                form.Children.Add(discovery);
                form.Children.Add(new TextBlock { Text = Localization.T("普通任务需要真实 @机器人，群和成员须经授权。"), TextWrapping = TextWrapping.Wrap });
            }
            else if (isApp)
            {
                appID = Add(platform == "feishu" ? "App ID" : "Client ID / AppKey", settings["Application"].S("AppID"));
                appID.IsReadOnly = settings.S("Version") != "";
                form.Children.Add(new TextBlock { Text = Localization.T("AppSecret（留空保留已保存值）"), Margin = new Thickness(0,16,0,8) });
                secret = new PasswordBox(); form.Children.Add(secret);
                if (platform == "dingtalk") robotCode = Add("RobotCode", settings["Application"].S("RobotCode"));
                form.Children.Add(new TextBlock { Text = Localization.T("在开放平台启用应用机器人和长连接 / Stream，发布到组织。"), TextWrapping = TextWrapping.Wrap });
                form.Children.Add(new TextBlock { Text = Localization.T("仅处理已登记群内的 @消息，不支持私聊。应用账号创建后不能更换。"), TextWrapping = TextWrapping.Wrap });
            }
            else
            {
                bot = Add(Localization.T("新机器人 ID（留空保持）"));
                form.Children.Add(new TextBlock { Text = Localization.T("新机器人 Secret（留空保持）"), Margin = new Thickness(0, 16, 0, 8) });
                secret = new PasswordBox(); form.Children.Add(secret);
            }
            if (settings.S("Version") == "")
            {
                owner = Add(Localization.T(isQQ ? "管理员 OpenID（/whoami 返回的用户 ID）" : "首次配置的机主稳定用户 ID"), isQQ || isApp ? "" : settings.S("Owner"));
                first = Add(Localization.T(isQQ ? "首个群 OpenID（可留空，先启用身份查询）" : "首次配置的群 ID"));
            }
            model = Add(Localization.T("默认模型（留空使用 Agent 默认值）"), settings["AgentSettings"].S("Model"));
            form.Children.Add(new TextBlock { Text = Localization.T("默认推理强度"), Margin = new Thickness(0, 14, 0, 7) });
            var codexEfforts = new[] { "", "none", "minimal", "low", "medium", "high", "xhigh" };
            var agyEfforts = new[] { "", "low", "medium", "high", "extra", "xhigh", "max" };
            effort = new ComboBox { ItemsSource = engine.SelectedIndex == 2 ? agyEfforts : codexEfforts, SelectedItem = settings["AgentSettings"].S("Effort") };
            form.Children.Add(effort);
            void ShowEngine()
            {
                bool isClaude = engine.SelectedIndex == 1;
                bool isAgy = engine.SelectedIndex == 2;
                model.IsEnabled = effort.IsEnabled = !isClaude;
                claudeNotice.Visibility = isClaude ? Visibility.Visible : Visibility.Collapsed;
                agyOptionsHost.Visibility = isAgy ? Visibility.Visible : Visibility.Collapsed;
                string priorEffort = effort.SelectedItem?.ToString() ?? "";
                effort.ItemsSource = isAgy ? agyEfforts : codexEfforts;
                effort.SelectedItem = (isAgy ? agyEfforts : codexEfforts).Contains(priorEffort) ? priorEffort : "";
            }
            engine.SelectionChanged += (_, _) => ShowEngine();
            ShowEngine();
            prompt = Add(Localization.T("机器人附加提示词（最多 8000 字符）"), settings["AgentSettings"].S("Prompt"));
            prompt.AcceptsReturn = true; prompt.TextWrapping = TextWrapping.Wrap; prompt.Height = 110; prompt.MaxLength = 8000;
            if (platform == "wecom" && first != null)
            {
                first.Name = "FirstWeComGroup";
                otherWeComGroups = Add(Localization.T("其他已核对的企微群 ID（选填，每行一个）"));
                otherWeComGroups.Name = "OtherWeComGroups";
                otherWeComGroups.AcceptsReturn = true;
                otherWeComGroups.MinHeight = 54;
                otherWeComGroups.MaxLength = 4096;
                var lifetime = new CancellationTokenSource();
                Closed += (_, _) => { lifetime.Cancel(); lifetime.Dispose(); };
                weComContext = new WeComChatEditor(this, client, settings["WeComChat"],
                    () => new[] { first.Text.Trim() }.Concat(OtherWeComGroups()),
                    () => (engine.SelectedIndex switch { 1 => "claude", 2 => "agy", _ => "codex" }, engine.SelectedIndex == 2 ? agyPath!.Text.Trim() : ""),
                    lifetime.Token);
                form.Children.Add(weComContext);
                first.TextChanged += (_, _) => weComContext.RefreshGroups();
                otherWeComGroups.TextChanged += (_, _) => weComContext.RefreshGroups();
                engine.SelectionChanged += async (_, _) =>
                {
                    weComContext.UpdateAgent();
                    if (weComContext.IsLoaded) await weComContext.LoadModelsAsync();
                };
            }
        }
        var feedback = new TextBlock { TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 14, 0, 0) };
        form.Children.Add(feedback);
        var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0, 18, 0, 0) };
        var cancel = new Button { Content = Localization.T("取消"), IsCancel = true };
        var review = new Button { Content = Localization.T("重新核对当前设置") };
        var save = new Button { Content = Localization.T("验证并保存（下次启动生效）"), Style = (Style)Application.Current.FindResource("Primary") };
        actions.Children.Add(review);
        actions.Children.Add(cancel);
        actions.Children.Add(save);
        Grid.SetRow(actions, 1);
        layout.Children.Add(actions);
        var expected = settings.S("Version");
        bool saving = false;
        CancellationTokenSource? pendingBinding = null;
        Closing += (_, e) => { if (saving || loggingIn) e.Cancel = true; };
        review.Click += async (_, _) => { try { var current = await client.SettingsAsync("read"); if (!current.B("Success")) throw new InvalidOperationException(current.S("Message")); var summary = Localization.F($"管理员：{current.S("Owner")}\n已保存机器人 ID：{current.S("BotIDMasked")}\n") + string.Join("\n", current["Paths"]!.AsObject().Select(p => p.Key + ": " + p.Value)) + Localization.T("\n\n现有群与成员名单将保留。是否采用这份设置作为本次保存基准？表单输入不会自动覆盖。"); if (MessageBox.Show(this, summary, Localization.T("核对当前设置"), MessageBoxButton.OKCancel) == MessageBoxResult.OK) { expected = current.S("Version"); feedback.Text = Localization.T("已采用刚刚核对的设置版本，表单输入已保留。"); } } catch (Exception ex) { feedback.Text = SafeText.Clean(ex.Message); } };
        save.Click += async (_, _) =>
        {
            if (saving || loggingIn || pendingBinding != null)
                return;
            if (isQQ && !paths && qqApp!.Text == "")
            {
                feedback.Text = Localization.T("请填写 QQ AppID。");
                return;
            }
            if (isApp && !paths && string.IsNullOrWhiteSpace(appID!.Text))
            {
                feedback.Text = Localization.T("请填写应用 App ID / Client ID。");
                return;
            }
            if (isQQ && owner != null && string.IsNullOrWhiteSpace(owner.Text))
            {
                feedback.Text = Localization.T("管理员 OpenID（/whoami 返回的用户 ID）");
                return;
            }
            if (inputs.Any(p => string.IsNullOrWhiteSpace(p.Value.Text)))
            {
                feedback.Text = Localization.T("路径不能为空。");
                return;
            }
            JsonObject? contextOptions = null;
            if (weComContext != null && !weComContext.TryBuild(out contextOptions, out var contextError))
            {
                feedback.Text = contextError;
                return;
            }
            Request = new JsonObject { ["Version"] = expected };
            if (paths)
            {
                var values = new JsonObject();
                foreach (var p in inputs)
                    values[p.Key] = p.Value.Text.Trim();
                Request["Paths"] = values;
            }
            else
            {
                if (isQQ) { Request["QQ"] = new JsonObject { ["Enabled"] = true, ["AppID"] = qqApp!.Text.Trim(), ["Discovery"] = discovery!.IsChecked == true }; Request["Secret"] = secret!.Password; }
                else if (isApp) { Request["BotID"] = appID!.Text.Trim(); Request["Secret"] = secret!.Password; if (robotCode != null) Request["RobotCode"] = robotCode.Text.Trim(); }
                else { Request["BotID"] = bot!.Text.Trim(); Request["Secret"] = secret!.Password; }
                string selectedAgent = engine!.SelectedIndex switch { 1 => "claude", 2 => "agy", _ => "codex" };
                var agentSettings = new JsonObject { ["Engine"] = selectedAgent, ["Model"] = model!.Text.Trim(), ["Effort"] = effort!.SelectedItem?.ToString() ?? "", ["Prompt"] = prompt!.Text };
                if (selectedAgent == "agy") agentSettings["AGYCommand"] = agyPath!.Text.Trim();
                Request["AgentSettings"] = agentSettings;
                if (owner != null)
                {
                    Request["Owner"] = owner.Text.Trim();
                    Request["FirstGroup"] = first!.Text.Trim();
                }
                if (contextOptions != null)
                {
                    Request["WeComChat"] = contextOptions;
                    var other = OtherWeComGroups();
                    if (other.Length != 0)
                        Request["InitialWeComGroups"] = new JsonArray(other.Select(id => (JsonNode?)JsonValue.Create(id)).ToArray());
                }
            }
            saving = true;
            save.IsEnabled = false;
            cancel.IsEnabled = false;
            review.IsEnabled = false;
            feedback.Text = Localization.T("正在校验并保存，请等待结果确认…");
            try
            {
                var reply = await client.SettingsAsync("save", Request);
                if (!reply.B("Success"))
                {
                    feedback.Text = reply.S("Message") + Localization.T(" 输入已保留；设置变化时请重新核对。");
                }
                else
                {
                    SavedReply = reply;
                    saving = false;
                    DialogResult = true;
                }
            }
            catch (Exception ex) { feedback.Text = SafeText.Clean(ex.Message) + Localization.T(" 输入已保留，请核对后再操作。"); }
            finally { saving = false; save.IsEnabled = true; cancel.IsEnabled = true; review.IsEnabled = true; }
        };
        if (owner != null && first != null && secret != null && (qqApp ?? appID ?? bot) is { } account)
        {
            var bind = new Button { Content = Localization.T("从群聊绑定身份"), HorizontalAlignment = HorizontalAlignment.Left };
            var bindingStatus = new TextBlock { TextWrapping = TextWrapping.Wrap };
            var bindingCommand = new TextBox { IsReadOnly = true, Visibility = Visibility.Collapsed };
            var bindingPanel = new StackPanel { Name = "FirstBinding", Margin = new Thickness(0, 16, 0, 0), Children = { bind, bindingStatus, bindingCommand } };
            form.Children.Insert(form.Children.IndexOf(owner) - 1, bindingPanel);
            (string Owner, string Group)? candidate = null;
            void ResetCandidate()
            {
                if (candidate is not { } previous) return;
                candidate = null;
                if (owner.Text == previous.Owner) owner.Clear();
                if (first.Text == previous.Group) first.Clear();
                bindingStatus.Text = "";
            }
            account.TextChanged += (_, _) => ResetCandidate();
            secret.PasswordChanged += (_, _) => ResetCandidate();
            if (robotCode != null) robotCode.TextChanged += (_, _) => ResetCandidate();
            Closed += (_, _) => pendingBinding?.Cancel();
            bind.Click += async (_, _) =>
            {
                if (pendingBinding != null)
                {
                    bind.IsEnabled = false;
                    pendingBinding.Cancel();
                    return;
                }
                if (saving || loggingIn || expected != "") return;
                var botID = account.Text.Trim();
                if (botID == "" || string.IsNullOrWhiteSpace(secret.Password))
                {
                    bindingStatus.Text = Localization.T("请先填写机器人 ID 和密钥。");
                    return;
                }
                using var session = new CancellationTokenSource();
                pendingBinding = session;
                Control?[] locked = [account, secret, robotCode, owner, first, save, review];
                foreach (var control in locked) if (control != null) control.IsEnabled = false;
                var code = Convert.ToHexString(RandomNumberGenerator.GetBytes(4));
                bind.Content = Localization.T("取消绑定");
                void ShowBindingCommand()
                {
                    if (session.IsCancellationRequested) return;
                    bindingStatus.Text = Localization.T("在目标群 @此机器人并发送下方指令。验证码两分钟内有效。");
                    bindingCommand.Text = "/bind " + code;
                    bindingCommand.Visibility = Visibility.Visible;
                    bindingCommand.BringIntoView();
                }
                bool waitForConnection = platform is "dingtalk" or "feishu";
                if (waitForConnection) bindingStatus.Text = Localization.T("连接 / 重试中");
                else ShowBindingCommand();
                try
                {
                    var result = await client.BindAsync(new()
                    {
                        ["BotID"] = botID, ["Secret"] = secret.Password,
                        ["RobotCode"] = robotCode?.Text.Trim() ?? "", ["Code"] = code
                    }, session.Token, waitForConnection ? ShowBindingCommand : null);
                    session.Token.ThrowIfCancellationRequested();
                    if (result.B("Success") && result.S("Owner") is { Length: > 0 } user && result.S("FirstGroup") is { Length: > 0 } group)
                    {
                        candidate = (user, group);
                        owner.Text = user;
                        first.Text = group;
                        bindingStatus.Text = Localization.T("已填入用户和群 ID。请核对后保存。");
                    }
                    else
                    {
                        bindingStatus.Text = Localization.T(result.S("Code") == "BindingBusy"
                            ? "此应用暂时无法绑定。请结束 PowerShell 连接测试或其他绑定后重试。"
                            : result.B("Expired") ? "验证码已过期。请重新发起绑定。" : "绑定未完成。请核对机器人凭据、平台连接和群权限后重试。");
                    }
                }
                catch (OperationCanceledException) when (session.IsCancellationRequested) { bindingStatus.Text = Localization.T("已取消绑定。"); }
                catch (Exception) { bindingStatus.Text = Localization.T("绑定未完成。请核对机器人凭据、平台连接和群权限后重试。"); }
                finally
                {
                    pendingBinding = null;
                    bindingCommand.Clear();
                    bindingCommand.Visibility = Visibility.Collapsed;
                    bind.Content = Localization.T("从群聊绑定身份");
                    bind.IsEnabled = true;
                    foreach (var control in locked) if (control != null) control.IsEnabled = true;
                }
            };
        }
        WindowCaption.Attach(this, layout);
    }
}
