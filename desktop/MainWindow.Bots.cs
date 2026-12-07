using System.Collections.ObjectModel;
using System.Text.Json.Nodes;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Data;

namespace Tongxu.Desktop;

public partial class MainWindow
{
    readonly ObservableCollection<ViewRow> _botRecords = [];
    readonly ObservableCollection<ViewRow> _removedBotRecords = [];
    DataGrid _removedBotTable = null!;
    TextBlock _emptyBots = null!;
    Button _renameBotButton = null!, _removeBotButton = null!;
    Expander _removedBots = null!;
    DateTime _nextCodexRecovery;
    ComboBox _botSelector = null!;
    DataGrid _botTable = null!;
    bool _botsChanging;

    FrameworkElement BuildBotList()
    {
        var stack = V();
        stack.Children.Add(T("机器人", 17, true));
        stack.Children.Add(T("选择机器人后，群、成员、任务、文档和配置均属于该机器人。多个机器人可同时运行。", 12, false, true));
        _botTable = Table(("名称", "Name", -2), ("消息平台", "PlatformLabel", 130), ("Agent", "AgentLabel", 120), ("运行状态", "BotStatus", 150));
        AddBotInstanceColumn(_botTable);
        var cells = new Style(typeof(DataGridCell), (Style)FindResource(typeof(DataGridCell)));
        var selected = new Trigger { Property = DataGridCell.IsSelectedProperty, Value = true };
        selected.Setters.Add(new Setter(BackgroundProperty, new DynamicResourceExtension("Selected")));
        selected.Setters.Add(new Setter(ForegroundProperty, new DynamicResourceExtension("Ink")));
        cells.Triggers.Add(selected);
        _botTable.CellStyle = cells;
        _botTable.Height = 170;
        _botTable.ItemsSource = _botRecords;
        _botTable.SelectionChanged += async (_, _) => { if (!_botsChanging && _ready && _botTable.SelectedItem is ViewRow row) await SelectBotFromUIAsync(row.Key); };
        stack.Children.Add(_botTable);
        var actions = Flow();
        actions.Children.Add(B("新增机器人", CreateBotAsync, "Primary"));
        _renameBotButton = B("重命名机器人", RenameBotAsync);
        _removeBotButton = B("移除机器人", RemoveBotAsync, "Danger");
        actions.Children.Add(_renameBotButton);
        actions.Children.Add(_removeBotButton);
        actions.Children.Add(B("共享 Codex 设置", EditSharedCodexAsync));
        stack.Children.Add(actions);
        _emptyBots = T("还没有机器人。请添加机器人，或从下方恢复已移除的机器人。", 13, false, true);
        stack.Children.Add(_emptyBots);
        var removed = new Expander { Header = Localization.T("已移除机器人"), Margin = new Thickness(0, 8, 0, 8) };
        _removedBots = removed;
        Localization.Bind(removed, HeaderedContentControl.HeaderProperty, "已移除机器人");
        var removedContent = V();
        _removedBotTable = Table(("名称", "Name", -2), ("消息平台", "PlatformLabel", 130), ("状态", "BotStatus", 180));
        AddBotInstanceColumn(_removedBotTable);
        _removedBotTable.Height = 140;
        _removedBotTable.ItemsSource = _removedBotRecords;
        removedContent.Children.Add(_removedBotTable);
        var removedActions = Flow();
        removedActions.Children.Add(B("恢复机器人", RestoreBotAsync));
        removedActions.Children.Add(B("彻底删除…", DeleteBotAsync, "Danger"));
        removedContent.Children.Add(removedActions);
        removed.Content = removedContent;
        stack.Children.Add(removed);
        return stack;
    }

    void AddBotInstanceColumn(DataGrid table)
    {
        var style = new Style(typeof(TextBlock), (Style)FindResource("CellText"));
        style.Setters.Add(new Setter(FrameworkElement.ToolTipProperty, new Binding(nameof(ViewRow.Key))));
        var column = new DataGridTextColumn { Binding = new Binding(nameof(ViewRow.InstanceLabel)), Width = 120, ElementStyle = style };
        Localization.Bind(column, DataGridColumn.HeaderProperty, "实例编号");
        table.Columns.Insert(0, column);
    }

    static string ShortBotID(string id) => id.Length > 8 ? id[..8] : id;

    async Task RefreshBotRegistryAsync()
    {
        var result = await Client.SettingsAsync("bots");
        Check(result);
        _botsChanging = true;
        try
        {
            var labels = result.Rows("Bots").Concat(result.Rows("RemovedBots"))
                .Select(bot => bot.S("ID")).GroupBy(ShortBotID)
                .SelectMany(group => group.Select(id => (ID: id, Label: group.Count() == 1 ? group.Key : id)))
                .ToDictionary(item => item.ID, item => item.Label);
            var existing = _botRecords.ToDictionary(r => r.Key);
            _botRecords.Clear();
            foreach (var bot in result.Rows("Bots"))
            {
                var data = bot.DeepClone();
                data["InstanceLabel"] = labels[bot.S("ID")];
                data["BotStatus"] = existing.GetValueOrDefault(bot.S("ID"))?.Data.S("BotStatus") ?? "正在读取…";
                _botRecords.Add(new ViewRow { Key = bot.S("ID"), Data = data });
            }
            var removedID = (_removedBotTable.SelectedItem as ViewRow)?.Key;
            _removedBotRecords.Clear();
            foreach (var bot in result.Rows("RemovedBots"))
            {
                var data = bot.DeepClone();
                data["InstanceLabel"] = labels[bot.S("ID")];
                data["BotStatus"] = bot.B("DeleteStarted") ? "清理未完成，可重试" : "已移除，数据保留";
                _removedBotRecords.Add(new ViewRow { Key = bot.S("ID"), Data = data });
            }
            _removedBotTable.SelectedItem = _removedBotRecords.FirstOrDefault(r => r.Key == removedID);
            if (!_botRecords.Any(r => r.Key == Client.InstanceID)) ResetBotView(_botRecords.FirstOrDefault()?.Key ?? "legacy");
            _emptyBots.Visibility = _botRecords.Count == 0 ? Visibility.Visible : Visibility.Collapsed;
            _botTable.Visibility = _botRecords.Count == 0 ? Visibility.Collapsed : Visibility.Visible;
            _renameBotButton.IsEnabled = _removeBotButton.IsEnabled = _botRecords.Count != 0;
            _botDetails.IsEnabled = _botRecords.Count != 0;
            _botDetails.Visibility = _botRecords.Count == 0 ? Visibility.Collapsed : Visibility.Visible;
            if (_botRecords.Count == 0 && _removedBotRecords.Count > 0) _removedBots.IsExpanded = true;
            for (int i = 1; i <= 4; i++) _pages[i].IsEnabled = _botRecords.Count != 0;
            Choices(_botSelector, _botRecords.Select(r => new Choice(r.Key, r.Name)));
            _botSelector.SelectedItem = ((IEnumerable<Choice>)_botSelector.ItemsSource).FirstOrDefault(c => c.ID == Client.InstanceID);
            _botTable.SelectedItem = _botRecords.FirstOrDefault(r => r.Key == Client.InstanceID);
        }
        finally { _botsChanging = false; }
    }
    async Task RefreshBotStatusesAsync()
    {
        using var gate = new SemaphoreSlim(4);
        await Task.WhenAll(_botRecords.Select(async row =>
        {
            await gate.WaitAsync();
            try
            {
                using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(3));
                var status = await new LocalClient(Client.Root, row.Key).SendAsync(new() { ["Action"] = "status" }, timeout.Token);
                var label = !status.B("Success") ? "暂不可确认" : status.B("Online") ? status["Status"].S("Service") == "stopping" ? "停止中" : "运行中" : _launchers.GetValueOrDefault(row.Key) is { IsCompleted: false } ? "启动检查中" : row.Data.B("Configured") ? "未启动" : "尚未配置";
                var data = row.Data!.DeepClone(); data["BotStatus"] = label; row.Data = data;
            }
            catch { var data = row.Data!.DeepClone(); data["BotStatus"] = "暂不可确认"; row.Data = data; }
            finally { gate.Release(); }
        }));
    }
    async Task SelectBotFromUIAsync(string id)
    {
        if (id == "" || id == Client.InstanceID) return;
        if (_commandPending || _exitPending || _closePending || _updateBusy)
        {
            RestoreBotSelection();
            return;
        }
        await RunAsync(async () => { await SwitchBotAsync(id); });
    }
    void RestoreBotSelection()
    {
        _botsChanging = true;
        _botSelector.SelectedItem = ((IEnumerable<Choice>)_botSelector.ItemsSource).FirstOrDefault(c => c.ID == Client.InstanceID);
        _botTable.SelectedItem = _botRecords.FirstOrDefault(r => r.Key == Client.InstanceID);
        _botsChanging = false;
    }
    async Task SwitchBotAsync(string id)
    {
        if (!_botRecords.Any(r => r.Key == id)) throw new InvalidOperationException(Localization.T("机器人不存在，请刷新列表。"));
        ResetBotView(id);
        RestoreBotSelection();
        await RefreshCoreAsync(true);
        Notice(Localization.T("已切换机器人；其他机器人继续按原状态运行。"));
    }
    void ResetBotView(string id)
    {
        Client = new LocalClient(Client.Root, id);
        _settings = _roster = _status = _taskDetail = null;
        _version = _owner = _loadedScope = "";
        _online = _serviceKnown = false;
        _members.Clear(); _disabled.Clear(); _tasks.Clear(); _documents.Clear();
        _eventOutput.Clear(); _docPrevious.Clear(); _docOffset = _docNext = _docTotal = 0;
        _docChanging = _rosterChanging = true;
        try
        {
            foreach (var box in new[] { _memberGroup, _disabledGroup, _taskGroup, _docGroup, _docScope }) box.ItemsSource = Array.Empty<Choice>();
        }
        finally { _docChanging = _rosterChanging = false; }
    }
    async Task CreateBotAsync()
    {
        var creation = new BotCreationWindow { Owner = this };
        if (creation.ShowDialog() != true) return;
        var reply = await Client.SettingsAsync("create", new() { ["Name"] = creation.BotName, ["Platform"] = creation.Platform });
        Check(reply);
        await RefreshBotRegistryAsync();
        await SwitchBotAsync(reply.S("ID"));
        await EditConfigurationAsync(false);
    }
    async Task PromptInitialBotNameAsync()
    {
        // A display name belongs to the user. Read-only legacy discovery never
        // invents or persists one; cancel keeps a neutral, temporary label.
        if (System.IO.File.Exists(System.IO.Path.Combine(AppPaths.DataRoot(Client.Root), "bots.json")) || !_botRecords.Any(r => r.Key == "legacy" && r.Data.B("Configured"))) return;
        var name = TextPrompt.Ask(this, Localization.T("为机器人命名"), Localization.T("填写你希望显示的机器人名称；以后可以随时重命名。"));
        if (name == null) return;
        await RunAsync(async () =>
        {
            Check(await new LocalClient(Client.Root).SettingsAsync("rename", new() { ["Name"] = name }));
            await RefreshBotRegistryAsync();
        });
    }
    async Task RenameBotAsync()
    {
        if (_botRecords.Count == 0) throw new InvalidOperationException("请先添加或恢复机器人。");
        var name = TextPrompt.Ask(this, Localization.T("重命名机器人"), Localization.T("新名称；不会修改平台 ID、目录或历史"));
        if (name == null) return;
        Check(await Client.SettingsAsync("rename", new() { ["Name"] = name }));
        await RefreshBotRegistryAsync();
    }
    async Task<List<LocalClient>> ReadAllBotClientsAsync()
    {
        var result = await Client.SettingsAsync("bots"); Check(result);
        return result.Rows("Bots").Select(b => new LocalClient(Client.Root, b.S("ID"))).ToList();
    }

    static string BotIdentity(ViewRow row, string name) =>
        $"{Localization.T("名称")}  {name}\n{Localization.T("消息平台")}  {row.PlatformLabel}\n{Localization.T("实例编号")}  {row.Key}";

    void WarnBotRemoval(string message)
    {
        Notice(message, true);
        if (!IsVerification)
            MessageBox.Show(this, message, Localization.T("移除机器人"), MessageBoxButton.OK, MessageBoxImage.Warning);
    }

    async Task RemoveBotAsync()
    {
        if (_botTable.SelectedItem is not ViewRow row) return;
        var target = new LocalClient(Client.Root, row.Key);
        if (_launchers.GetValueOrDefault(row.Key) is { IsCompleted: false })
        {
            WarnBotRemoval(Localization.T("请先停止机器人，等服务退出后再移除。"));
            return;
        }
        JsonNode preflight;
        try { preflight = await target.SettingsAsync("remove-check"); }
        catch (Exception ex) when (ex is InvalidOperationException or System.ComponentModel.Win32Exception or System.IO.IOException)
        {
            WarnBotRemoval(Localization.T("无法确认机器人已停止，请刷新后重试。"));
            return;
        }
        if (!preflight.B("Success"))
        {
            WarnBotRemoval(Localization.T(preflight.S("Message")));
            return;
        }
        if (!Confirm(Localization.T("移除机器人"), BotIdentity(row, row.Name) + "\n\n" + Localization.T("移除后保留数据，可在已移除列表中恢复。"))) return;
        var result = await target.SettingsAsync("remove");
        if (!result.B("Success"))
        {
            WarnBotRemoval(Localization.T(result.S("Message")));
            return;
        }
        await RefreshCoreAsync(true);
        Notice(result.S("Message"));
    }

    async Task RestoreBotAsync()
    {
        if (_removedBotTable.SelectedItem is not ViewRow row) throw new InvalidOperationException("请选择已移除的机器人。");
        if (row.Data.B("DeleteStarted")) throw new InvalidOperationException("已开始彻底删除，不能恢复；请重试清理。");
        var reply = await new LocalClient(Client.Root, row.Key).SettingsAsync("restore"); Check(reply);
        await RefreshBotRegistryAsync();
        await SwitchBotAsync(row.Key);
        Notice(reply.S("Message"));
    }

    static string DeletionSummary(JsonNode? plan) =>
        "将删除（文件夹包含其内容）：\n" + string.Join("\n", plan?["DeletePaths"]?.AsArray().Select(p => p?.GetValue<string>()) ?? []) +
        "\n\n将保留：\n" + string.Join("\n", plan.Rows("KeepPaths").Select(p => p.S("Path") + " — " + p.S("Reason"))) +
        "\n\n此前已删除：\n" + string.Join("\n", plan?["DeletedPaths"]?.AsArray().Select(p => p?.GetValue<string>()) ?? []) +
        "\n\n删除未完成（目录内可能已有部分文件被删除）：\n" + string.Join("\n", plan?["FailedPaths"]?.AsArray().Select(p => p?.GetValue<string>()) ?? []);

    async Task DeleteBotAsync()
    {
        if (_removedBotTable.SelectedItem is not ViewRow row) throw new InvalidOperationException("请选择已移除的机器人。");
        var target = new LocalClient(Client.Root, row.Key);
        var preview = await target.SettingsAsync("delete-preview"); Check(preview);
        var plan = preview["Plan"]!;
        var name = TextPrompt.Ask(this, Localization.T("彻底删除机器人"), BotIdentity(row, plan.S("Name")) + "\n\n" + DeletionSummary(plan) + $"\n\n软件内无法恢复。请输入机器人名称“{plan.S("Name")}”确认：");
        if (name == null) return;
        if (name != plan.S("Name")) throw new InvalidOperationException("名称不匹配，未删除。");
        var reply = await target.SettingsAsync("delete", new() { ["Name"] = name, ["Version"] = plan.S("Version") });
        await RefreshBotRegistryAsync();
        var summary = DeletionSummary(new JsonObject { ["DeletePaths"] = new JsonArray(), ["KeepPaths"] = reply["KeepPaths"]?.DeepClone(), ["DeletedPaths"] = reply["DeletedPaths"]?.DeepClone(), ["FailedPaths"] = reply["FailedPaths"]?.DeepClone() });
        var report = new Window { Owner = this, Title = Localization.T("删除结果"), Width = 720, Height = 520, WindowStartupLocation = WindowStartupLocation.CenterOwner };
        var body = new Grid { Margin = new Thickness(24) };
        body.RowDefinitions.Add(new RowDefinition());
        body.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        body.Children.Add(new TextBox { Text = reply.S("Message") + "\n\n" + summary, IsReadOnly = true, TextWrapping = TextWrapping.Wrap, VerticalScrollBarVisibility = ScrollBarVisibility.Auto });
        var close = new Button { Content = Localization.T("关闭"), IsCancel = true, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0, 12, 0, 0) };
        close.Click += (_, _) => report.Close();
        Put(body, close, 1);
        WindowCaption.Attach(report, body);
        report.ShowDialog();
        Notice(reply.S("Message"), !reply.B("Success"));
    }

    async Task RecoverCodexAsync(bool force)
    {
        if (IsVerification || _settings.S("Agent") == "agy" || !force && DateTime.UtcNow < _nextCodexRecovery) return;
        _nextCodexRecovery = DateTime.UtcNow.AddSeconds(15);
        var reply = await Client.SettingsAsync("codex-recover"); Check(reply);
        if (reply.S("State") == "repaired") _settings = null;
        if (reply.S("Message") != "") Notice(reply.S("Message"), reply.S("State") is "manual" or "incompatible");
    }
}
