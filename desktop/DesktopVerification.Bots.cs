using System.Text.Json.Nodes;

namespace Tongxu.Desktop;

public partial class MainWindow
{
    internal async Task VerifyRemoveRunningBotAsync()
    {
        await NavigateAsync(0);
        if (!_online) throw new InvalidOperationException("Removal test requires the synthetic online service.");
        var original = Client;
        var activeBefore = _botRecords.Select(row => row.Key).ToArray();
        var removedBefore = _removedBotRecords.Select(row => row.Key).ToArray();
        await RemoveBotAsync();
        var status = await original.SendAsync(new() { ["Action"] = "status" }); Check(status);
        await RefreshBotRegistryAsync();
        if (!status.B("Online") || !activeBefore.SequenceEqual(_botRecords.Select(row => row.Key)) ||
            !removedBefore.SequenceEqual(_removedBotRecords.Select(row => row.Key)) ||
            _notice.Text != Localization.T("服务或配置正在使用中，请先停止服务后重试。"))
            throw new InvalidOperationException("Removing an online bot did not warn and leave the service and both lists unchanged.");
    }

    internal async Task VerifyBotLifecycleAsync(string evidence)
    {
        await NavigateAsync(0);
        var original = Client.InstanceID;
        const string sharedName = "同名测试机器人";
        async Task<string> CreateQQAsync()
        {
            var created = await Client.SettingsAsync("create", new() { ["Name"] = sharedName, ["Platform"] = "qq" });
            Check(created);
            return created.S("ID");
        }
        var first = await CreateQQAsync();
        var second = await CreateQQAsync();
        await RefreshBotRegistryAsync();
        var firstRow = _botRecords.Single(row => row.Key == first);
        var secondRow = _botRecords.Single(row => row.Key == second);
        if (firstRow.Name != secondRow.Name || firstRow.InstanceLabel == secondRow.InstanceLabel)
            throw new InvalidOperationException("Same-name active bots cannot be distinguished by their instance numbers.");
        foreach (var id in _botRecords.Select(row => row.Key).ToArray())
        {
            await SwitchBotAsync(id);
            await RemoveBotAsync();
            if (_botRecords.Any(row => row.Key == id) || !_removedBotRecords.Any(row => row.Key == id))
                throw new InvalidOperationException("A stopped bot could not be removed.");
        }
        firstRow = _removedBotRecords.Single(row => row.Key == first);
        secondRow = _removedBotRecords.Single(row => row.Key == second);
        if (firstRow.InstanceLabel == secondRow.InstanceLabel || !BotIdentity(firstRow, firstRow.Name).Contains(first, StringComparison.Ordinal))
            throw new InvalidOperationException("Same-name archived bots cannot be distinguished.");
        var target = new LocalClient(Client.Root, first);
        var preview = await target.SettingsAsync("delete-preview"); Check(preview);
        Check(await target.SettingsAsync("delete", new() { ["Name"] = sharedName, ["Version"] = preview["Plan"].S("Version") }));
        await RefreshBotRegistryAsync();
        if (_removedBotRecords.Any(row => row.Key == first) || !_removedBotRecords.Any(row => row.Key == second))
            throw new InvalidOperationException("Permanent deletion did not affect exactly one same-name bot.");
        await System.Windows.Threading.Dispatcher.Yield(System.Windows.Threading.DispatcherPriority.ContextIdle);
        if (_emptyBots.Visibility != System.Windows.Visibility.Visible || _botDetails.IsEnabled || _startButton.IsEnabled || _members.Count != 0 || _documents.Count != 0)
            throw new InvalidOperationException("Empty bot state retained controls or another bot's data.");
        _removedBotTable.UpdateLayout();
        if (_removedBotRecords.Count == 0 || _removedBotTable.ItemContainerGenerator.ContainerFromIndex(0) is not System.Windows.Controls.DataGridRow)
            throw new InvalidOperationException("Removed bot list did not render its retained entries.");
        DesktopVerification.Capture(this, System.IO.Path.Combine(evidence, "desktop-bots-empty.png"), 1040, 740);
        _removedBotTable.SelectedItem = _removedBotRecords.Single(r => r.Key == original);
        await RestoreBotAsync();
        if (Client.InstanceID != original || _online || !_botDetails.IsEnabled || _botRecords.Count != 1)
            throw new InvalidOperationException("Restoring a bot did not preserve a stopped instance.");
        DesktopVerification.Capture(this, System.IO.Path.Combine(evidence, "desktop-bots-restored.png"), 1040, 740);
    }

    internal async Task VerifyMultipleBotsAsync(string evidence)
    {
        var original = Client;
        Check(await Client.SettingsAsync("rename", new() { ["Name"] = "测试机器人 A" }));
        var originalSettings = await Client.SettingsAsync("read"); Check(originalSettings);
        var originalBytes = await System.IO.File.ReadAllBytesAsync(Client.OperatorSettings);
        var pending = await Client.SettingsAsync("save", new()
        {
            ["Version"] = originalSettings.S("Version"),
            ["AgentSettings"] = new JsonObject { ["Model"] = "pending-fixture-model", ["Effort"] = "high", ["Prompt"] = "pending instructions" }
        }); Check(pending);
        var pendingRead = await Client.SettingsAsync("read"); Check(pendingRead);
        if (!pendingRead.B("PendingRestart") || pendingRead["AgentSettings"].S("Model") != "pending-fixture-model" || !(await System.IO.File.ReadAllBytesAsync(Client.OperatorSettings)).SequenceEqual(originalBytes))
            throw new InvalidOperationException("Online configuration must wait for restart without rewriting the live roster.");
        var created = await Client.SettingsAsync("create", new() { ["Name"] = "测试机器人 B" }); Check(created);
        var second = new LocalClient(Client.Root, created.S("ID"));
        var saved = await second.SettingsAsync("save", new()
        {
            ["Version"] = "", ["Owner"] = "second-bot-owner", ["FirstGroup"] = "fixture-group",
            ["BotID"] = "second-synthetic-bot", ["Secret"] = "synthetic-fixture-only-not-a-credential",
            ["AgentSettings"] = new JsonObject { ["Model"] = "", ["Effort"] = "", ["Prompt"] = "second bot instructions" }
        }); Check(saved);
        var secondSettings = await second.SettingsAsync("read"); Check(secondSettings);
        if (secondSettings["Paths"].S("CodexHome") != originalSettings["Paths"].S("CodexHome") || secondSettings["Paths"].S("CodexCommand") != originalSettings["Paths"].S("CodexCommand"))
            throw new InvalidOperationException("Bots should use one managed Codex executable/account.");
        if (secondSettings["Paths"].S("DataDir") == originalSettings["Paths"].S("DataDir"))
            throw new InvalidOperationException("Bot persistent data directories overlap.");
        await RefreshBotRegistryAsync();
        await RunAsync(() => SwitchBotAsync(second.InstanceID));
        if (Client.InstanceID != second.InstanceID || _owner != "second-bot-owner" || _online || _tasks.Count != 0 || _documents.Count != 0 || _eventOutput.Text != "" || _members.Any(m => m.User == "alice"))
            throw new InvalidOperationException("Switching bots retained another bot's view or state.");
        await MutationAsync(new() { ["Action"] = "add", ["Group"] = "fixture-group", ["User"] = "second-only-member" });
        var updated = await second.SendAsync(new() { ["Action"] = "list" }); Check(updated);
        if (!updated.Rows("Groups").Single().Rows("Members").Any(u => u.S("ID") == "second-only-member"))
            throw new InvalidOperationException("Offline management was blocked by another running bot.");
        await RunAsync(() => SwitchBotAsync(original.InstanceID));
        if (!_online || _owner != originalSettings.S("Owner") || _members.Any(m => m.User == "second-only-member"))
            throw new InvalidOperationException("Returning to the running bot changed its roster or service.");
        await NavigateAsync(0);
        await System.Windows.Threading.Dispatcher.Yield(System.Windows.Threading.DispatcherPriority.ContextIdle);
        DesktopVerification.Capture(this, System.IO.Path.Combine(evidence, "desktop-multiple-bots.png"), 1200, 860);
    }
}
