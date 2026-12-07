using System.IO;
using System.Text.Json.Nodes;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using Microsoft.Win32;

namespace Tongxu.Desktop;

internal sealed class WeComChatEditor : StackPanel
{
    readonly LocalClient _client;
    readonly Func<IEnumerable<string>> _targetGroups;
    readonly Func<(string Agent, string AGYCommand)> _connection;
    readonly CancellationToken _closed;
    readonly TextBlock _status = new() { TextWrapping = TextWrapping.Wrap };
    readonly TextBlock _modelStatus = new() { TextWrapping = TextWrapping.Wrap, Margin = new(0, 5, 0, 0) };
    readonly Button _refreshModels = Button("获取接话模型列表");
    readonly Image _qr = new() { Width = 200, Height = 200, Visibility = Visibility.Collapsed };
    readonly StackPanel _groups = new();
    readonly TextBox _cli, _authDir, _zone;
    readonly ComboBox _model = new(), _effort = new();
    readonly Dictionary<string, GroupRow> _rows = new(StringComparer.Ordinal);
    Choice[] _readable = [];
    JsonNode[] _models = [];
    string _modelAgent;
    bool _busy, _loadingModels;

    public WeComChatEditor(Window window, LocalClient client, JsonNode? saved, Func<IEnumerable<string>> targetGroups,
        Func<(string Agent, string AGYCommand)> connection, CancellationToken closed)
    {
        _client = client;
        _targetGroups = targetGroups;
        _connection = connection;
        _closed = closed;
        _modelAgent = saved.S("Agent");
        Children.Add(new TextBlock { Text = Localization.T("企微群上下文"), FontSize = 19, FontWeight = FontWeights.SemiBold, Margin = new(0, 16, 0, 8) });
        Children.Add(new TextBlock
        {
            Text = Localization.T("扫码一次后，为每个同序群选择同一个企微群并验证。只有开启的群才会读取普通消息。"),
            TextWrapping = TextWrapping.Wrap,
        });
        var authActions = Buttons();
        var authorize = Button("扫码授权");
        var discover = Button("查找可读群");
        authActions.Children.Add(authorize);
        authActions.Children.Add(discover);
        Children.Add(authActions);
        AutomationProperties.SetLiveSetting(_status, AutomationLiveSetting.Polite);
        AutomationProperties.SetName(_qr, Localization.T("企微授权二维码"));
        Children.Add(_status);
        Children.Add(_qr);
        Children.Add(_groups);

        var advanced = new StackPanel();
        _cli = new TextBox { Text = saved.S("CLIPath"), MaxLength = 1024 };
        _authDir = new TextBox { Text = saved.S("CLIConfigDir"), MaxLength = 1024 };
        _zone = new TextBox { Text = saved.S("ReadTimeZone"), MaxLength = 80 };
        Add(advanced, "企微 CLI 程序", _cli);
        var browse = Button("选择程序");
        advanced.Children.Add(browse);
        Add(advanced, "企微授权目录", _authDir);
        Add(advanced, "企微消息时区", _zone);
        Children.Add(new Expander
        {
            Header = Localization.T("企微读取设置"), Content = advanced, Margin = new(0, 8, 0, 0),
            Style = (Style)Application.Current.FindResource("InlineExpander"),
        });

        Add(this, "接话模型", _model);
        _modelStatus.SetResourceReference(TextBlock.ForegroundProperty, "Muted");
        AutomationProperties.SetLiveSetting(_modelStatus, AutomationLiveSetting.Polite);
        Children.Add(_modelStatus);
        Add(this, "接话思考强度", _effort);
        Children.Add(_refreshModels);
        if (saved.S("Model") is { Length: > 0 } model && _modelAgent == _connection().Agent)
        {
            SetChoices(_model, [new(model, model)], model);
            SetEfforts(null, saved.S("Effort"));
        }
        _model.SelectionChanged += (_, _) =>
        {
            var selected = _models.FirstOrDefault(item => item.S("model") == Selected(_model));
            if (selected != null) SetEfforts(selected, selected.S("defaultReasoningEffort"));
        };
        foreach (var group in saved.Rows("Groups"))
        {
            var id = group.S("Group");
            _rows[id] = CreateRow(id, group);
        }
        RefreshGroups();
        foreach (var input in new[] { _cli, _authDir, _zone })
            input.TextChanged += (_, _) => InvalidateMappings();
        browse.Click += (_, _) =>
        {
            var picker = new OpenFileDialog { Filter = "wecom-cli.exe|wecom-cli.exe" };
            if (picker.ShowDialog(window) == true) _cli.Text = picker.FileName;
        };
        authorize.Click += async (_, _) => await RunAsync(async () =>
        {
            Report(Localization.T("正在获取企微授权二维码…"));
            // A new authorization must not change the running service's account.
            var directory = Path.Combine(client.BotDirectory, "wecom-cli-" + Guid.NewGuid().ToString("N"));
            if (!await client.AuthorizeWeComAsync(_cli.Text.Trim(), directory, code =>
            {
                _qr.Source = code;
                _qr.Visibility = Visibility.Visible;
                _qr.BringIntoView();
                Report(Localization.T("请用企业微信扫描页面中的二维码。"));
            }, _closed))
            {
                Report(Localization.T("扫码授权未完成，请重试。"));
                return;
            }
            _qr.Visibility = Visibility.Collapsed;
            _authDir.Text = directory;
            await DiscoverAsync();
        });
        discover.Click += async (_, _) => await RunAsync(DiscoverAsync);
        Loaded += async (_, _) => await LoadModelsAsync();
        _model.DropDownOpened += async (_, _) => { if (_models.Length == 0) await LoadModelsAsync(); };
        _refreshModels.Click += async (_, _) => await LoadModelsAsync();
    }

    public void RefreshGroups()
    {
        _groups.Children.Clear();
        foreach (var group in _targetGroups().Where(id => id.Length != 0).Distinct(StringComparer.Ordinal))
        {
            if (!_rows.TryGetValue(group, out var row))
                _rows[group] = row = CreateRow(group, null);
            _groups.Children.Add(row.Panel);
        }
    }

    public void UpdateAgent()
    {
        if (_modelAgent == _connection().Agent) return;
        _models = [];
        _model.ItemsSource = null;
        _effort.ItemsSource = null;
        _modelAgent = "";
    }

    public void Report(string text) => _status.Text = text;

    public bool TryBuild(out JsonObject options, out string error)
    {
        options = new();
        if (_busy)
        {
            error = Localization.T("请等待当前上下文设置操作完成。");
            return false;
        }
        UpdateAgent();
        var model = Selected(_model);
        var groups = new JsonArray();
        foreach (var id in _targetGroups().Where(id => id.Length != 0).Distinct(StringComparer.Ordinal))
        {
            if (!_rows.TryGetValue(id, out var row)) continue;
            var mode = Selected(row.Mode);
            if (mode == "off" && row.Verified is null) continue;
            var preview = mode == "observe" && row.Preview.IsChecked == true;
            if (model == "" && row.Verified != null &&
                ((mode == "reply" && row.SavedMode != "reply") || (preview && !row.SavedPreview)))
            {
                error = Localization.T("请先选择接话模型。");
                return false;
            }
            groups.Add(new JsonObject
            {
                ["Group"] = id, ["ReadChatID"] = row.Verified?.ID ?? "", ["Label"] = row.Verified?.Label ?? "",
                ["Mode"] = mode, ["Preview"] = preview,
            });
        }
        options = new()
        {
            ["CLIPath"] = _cli.Text.Trim(), ["CLIConfigDir"] = _authDir.Text.Trim(), ["ReadTimeZone"] = _zone.Text.Trim(),
            ["Model"] = model, ["Effort"] = Selected(_effort), ["Agent"] = model == "" ? "" : _modelAgent,
            ["Groups"] = groups,
        };
        error = "";
        return true;
    }

    GroupRow CreateRow(string id, JsonNode? saved)
    {
        var row = new GroupRow(saved);
        row.Panel.Children.Add(new TextBlock { Text = id, TextWrapping = TextWrapping.Wrap, FontWeight = FontWeights.SemiBold });
        SetChoices(row.Mode, new[] { "off", "observe", "reply" }.Select(mode => new Choice(mode, ModeLabel(mode))).ToArray(), row.SavedMode);
        Add(row.Panel, "本群模式", row.Mode);
        Add(row.Panel, "对应的可读企微群", row.Reader);
        SetReaders(row);
        var verify = Button("验证本群读权限");
        row.Panel.Children.Add(verify);
        row.Panel.Children.Add(row.State);
        row.Panel.Children.Add(row.Preview);
        ShowRowState(row);
        row.Mode.SelectionChanged += (_, _) => ShowRowState(row);
        row.Reader.SelectionChanged += (_, _) =>
        {
            if (!row.LoadingReaders && Selected(row.Reader) != row.Verified?.ID)
                row.Verified = null;
            ShowRowState(row);
        };
        verify.Click += async (_, _) => await RunAsync(async () =>
        {
            var choice = row.Reader.SelectedItem as Choice;
            if (choice is not { ID.Length: > 0 }) { Report(Localization.T("请先选择对应的可读企微群。")); return; }
            if (Selected(row.Mode) == "off") { Report(Localization.T("请先为本群选择读取模式。")); return; }
            var auth = _authDir.Text;
            var cli = _cli.Text;
            var zone = _zone.Text;
            row.Verified = null;
            row.State.Text = Localization.T("正在验证本群读权限…");
            var request = ReaderRequest();
            request["ReadChatID"] = choice.ID;
            var reply = await _client.WeComGroupsAsync(request, _closed);
            if (auth != _authDir.Text || cli != _cli.Text || zone != _zone.Text || Selected(row.Reader) != choice.ID) return;
            if (!reply.B("Success")) { row.State.Text = ReadError(reply); return; }
            row.Verified = choice;
            ShowRowState(row);
            Report(Localization.T("本群读权限已验证。"));
        });
        return row;
    }

    void InvalidateMappings()
    {
        _readable = [];
        foreach (var row in _rows.Values)
        {
            row.Verified = null;
            SetReaders(row);
        }
    }

    void SetReaders(GroupRow row)
    {
        var prior = Selected(row.Reader);
        var options = new[] { new Choice("", Localization.T("暂未选择")) }.Concat(_readable).ToList();
        if (row.Verified is { } saved && !options.Any(option => option.ID == saved.ID))
            options.Add(saved);
        row.LoadingReaders = true;
        SetChoices(row.Reader, options.ToArray(), row.Verified?.ID ?? (options.Any(choice => choice.ID == prior) ? prior : ""));
        row.LoadingReaders = false;
        ShowRowState(row);
    }

    static void ShowRowState(GroupRow row)
    {
        var mode = Selected(row.Mode);
        row.Preview.Visibility = mode == "observe" ? Visibility.Visible : Visibility.Collapsed;
        row.State.Text = mode == "off" ? "" : Localization.T(row.Verified != null ? "本群读权限已验证。" : "待读群授权或验证");
    }

    async Task DiscoverAsync()
    {
        Report(Localization.T("正在查找可读群…"));
        var request = ReaderRequest();
        var reply = await _client.WeComGroupsAsync(request, _closed);
        if (request.S("CLIConfigDir") != _authDir.Text.Trim() || request.S("CLIPath") != _cli.Text.Trim() ||
            request.S("ReadTimeZone") != _zone.Text.Trim()) return;
        if (!reply.B("Success")) { Report(ReadError(reply)); return; }
        _readable = reply.Rows("Chats").Select(item =>
        {
            var id = item.S("chat_id");
            return new Choice(id, ReaderLabel(item.S("chat_name"), id));
        }).Where(choice => choice.ID != "").DistinctBy(choice => choice.ID).ToArray();
        foreach (var row in _rows.Values) SetReaders(row);
        Report(Localization.T(_readable.Length == 0 ? "近一天没有可读的群。" : "请选择与目标群相同的企微群。"));
    }

    internal async Task LoadModelsAsync()
    {
        if (_loadingModels || _closed.IsCancellationRequested) return;
        _loadingModels = true;
        _refreshModels.IsEnabled = false;
        var current = _connection();
        _modelStatus.Text = Localization.T("正在获取接话模型列表…");
        try
        {
            var reply = await _client.SettingsAsync("chat-models", new() { ["Agent"] = current.Agent, ["AGYCommand"] = current.AGYCommand }, _closed);
            if (current == _connection())
            {
                var models = reply.Rows("Models").Where(item => item.S("model") != "").ToArray();
                if (!reply.B("Success") || models.Length == 0)
                {
                    _modelStatus.Text = Localization.T("接话模型列表暂不可用，请核对机器人连接和登录。");
                }
                else
                {
                    var previousModel = _modelAgent == current.Agent ? Selected(_model) : "";
                    var previousEffort = Selected(_effort);
                    _modelAgent = current.Agent;
                    _models = models;
                    var choices = models.Select(item => new Choice(item.S("model"), item.S("displayName") is { Length: > 0 } label ? label : item.S("model"))).ToArray();
                    SetChoices(_model, choices, previousModel);
                    var selected = models.FirstOrDefault(item => item.S("model") == previousModel);
                    SetEfforts(selected, previousEffort);
                    _modelStatus.Text = reply.B("TemporaryHome")
                        ? Localization.F($"已找到 {models.Length} 个本机 Codex 模型，连接后可刷新。")
                        : Localization.F($"已找到 {models.Length} 个可选模型");
                }
            }
        }
        catch (Exception ex) when (!_closed.IsCancellationRequested) { _modelStatus.Text = SafeText.Clean(ex.Message); }
        catch (Exception) when (_closed.IsCancellationRequested) { }
        finally
        {
            _loadingModels = false;
            _refreshModels.IsEnabled = true;
        }
        if (current != _connection()) await LoadModelsAsync();
    }

    void SetEfforts(JsonNode? model, string preferred)
    {
        var supported = model.Rows("supportedReasoningEfforts").Select(option => option.S("reasoningEffort")).Where(value => value != "").Distinct().ToArray();
        var choices = new[] { new Choice("", Localization.T("模型默认值")) }.Concat(supported.Select(value => new Choice(value, value))).ToList();
        if (model == null && preferred != "") choices.Add(new(preferred, preferred));
        var effort = choices.Any(choice => choice.ID == preferred) ? preferred : model.S("defaultReasoningEffort");
        SetChoices(_effort, choices.ToArray(), effort);
    }

    JsonObject ReaderRequest() => new() { ["CLIPath"] = _cli.Text.Trim(), ["CLIConfigDir"] = _authDir.Text.Trim(), ["ReadTimeZone"] = _zone.Text.Trim() };
    static string ReadError(JsonNode reply) => Localization.T(reply.S("Code") == "permission"
        ? "当前企微账号没有读群权限。" : "读群检查未通过，请核对授权、程序路径和消息时区。");

    async Task RunAsync(Func<Task> action)
    {
        if (_busy) return;
        _busy = true;
        try { await action(); }
        catch (OperationCanceledException) when (_closed.IsCancellationRequested) { }
        catch (OperationCanceledException) { Report(Localization.T("二维码已过期，请重新扫码授权。")); }
        catch (Exception ex) { if (!_closed.IsCancellationRequested) Report(SafeText.Clean(ex.Message)); }
        finally { _busy = false; _qr.Visibility = Visibility.Collapsed; _qr.Source = null; }
    }

    static void Add(Panel panel, string caption, Control control)
    {
        var label = new TextBlock { Text = Localization.T(caption), Margin = new(0, 8, 0, 4) };
        AutomationProperties.SetLabeledBy(control, label);
        panel.Children.Add(label);
        panel.Children.Add(control);
    }
    static Button Button(string label) => new() { Content = Localization.T(label), HorizontalAlignment = HorizontalAlignment.Left, Margin = new(0, 7, 8, 0) };
    static WrapPanel Buttons() => new() { Margin = new(0, 4, 0, 8) };
    static string Selected(ComboBox control) => (control.SelectedItem as Choice)?.ID ?? "";
    static string ReaderLabel(string name, string id)
    {
        var label = name == "" ? Localization.T("未命名群") : name;
        return string.Concat(label.EnumerateRunes().Take(90)) + " · " + id[^Math.Min(10, id.Length)..];
    }
    static void SetChoices(ComboBox control, Choice[] choices, string selected)
    {
        control.ItemsSource = choices;
        control.SelectedItem = choices.FirstOrDefault(choice => choice.ID == selected);
    }
    internal static string ModeLabel(string value) => Localization.T(value switch
    {
        "observe" => "只观察", "reply" => "自动接话", _ => "仅 @ 时响应",
    });

    sealed class GroupRow(JsonNode? saved)
    {
        internal readonly StackPanel Panel = new() { Margin = new(0, 12, 0, 8) };
        internal readonly ComboBox Mode = new(), Reader = new();
        internal readonly TextBlock State = new() { TextWrapping = TextWrapping.Wrap };
        internal readonly CheckBox Preview = new() { Content = Localization.T("预览拟回复"), IsChecked = saved.B("Preview"), Margin = new(0, 6, 0, 0) };
        internal readonly string SavedMode = saved.S("Mode") is { Length: > 0 } mode ? mode : "off";
        internal readonly bool SavedPreview = saved.B("Preview");
        internal Choice? Verified = saved.S("ReadChatID") is { Length: > 0 } id
            ? new Choice(id, saved.S("Label") is { Length: > 0 } label ? label : ReaderLabel("", id)) : null;
        internal bool LoadingReaders;
    }
}
