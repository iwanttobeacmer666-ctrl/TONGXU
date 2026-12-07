using System.Text.Json.Nodes;
using System.Windows;

namespace Tongxu.Desktop;

public partial class MainWindow
{
    internal async Task VerifyQQRobotAsync(string evidence)
    {
        var previous = Client.InstanceID;
        var created = await Client.SettingsAsync("create", new() { ["Name"] = "测试 QQ 助手", ["Platform"] = "qq" }); Check(created);
        var qq = new LocalClient(Client.Root, created.S("ID"));
        var saved = await qq.SettingsAsync("save", new()
        {
            ["Version"] = "", ["Owner"] = "42", ["FirstGroup"] = "",
            ["Secret"] = "synthetic-qq-secret",
            ["QQ"] = new JsonObject { ["Enabled"] = true, ["AppID"] = "999", ["Discovery"] = true }
        }); Check(saved);
        await RefreshBotRegistryAsync();
        await RunAsync(() => SwitchBotAsync(qq.InstanceID));
        if (_settings.S("Platform") != "qq" || !_settings.B("HasCredentials") || _owner != "qq:999:42" || !_startButton.IsEnabled || Selected(_connectionPlatform) != "qq" || Groups.Any())
            throw new InvalidOperationException("QQ configuration or initial discovery was still coupled to WeCom.");
        var dialog = new ConfigurationWindow(qq, _settings!, false);
        DesktopVerification.CaptureElement((FrameworkElement)dialog.Content, System.IO.Path.Combine(evidence,"desktop-qq-config.png"),724,590);
        dialog.Close();
        var creation = new BotCreationWindow();
        DesktopVerification.CaptureElement((FrameworkElement)creation.Content, System.IO.Path.Combine(evidence,"desktop-create-platform.png"),520,360);
        creation.Close();
        var shared = await qq.SettingsAsync("codex-read"); Check(shared);
        var common = new SharedCodexWindow(qq, shared);
        DesktopVerification.CaptureElement((FrameworkElement)common.Content, System.IO.Path.Combine(evidence,"desktop-shared-codex.png"),700,450);
        common.Close();
        var blocked = await qq.SettingsAsync("codex-save", new() { ["Version"] = shared.S("Version"), ["Paths"] = shared["Paths"]!.DeepClone() });
        if (blocked.B("Success")) throw new InvalidOperationException("Shared Codex changed while the WeCom fixture was running.");
        await MutationAsync(new() { ["Action"] = "group-add", ["Group"] = "GROUP_aB" });
        await MutationAsync(new() { ["Action"] = "add", ["Group"] = "GROUP_aB", ["User"] = "MEMBER_xY" });
        if (!Groups.Any(g => g.S("ID") == "qq:999:GROUP_aB" && g.Rows("Members").Any(m => m.S("ID") == "qq:999:MEMBER_xY")))
            throw new InvalidOperationException("QQ OpenID enrollment did not reach the selected application.");
        await NavigateAsync(0);
        DesktopVerification.Capture(this, System.IO.Path.Combine(evidence,"desktop-qq-robot.png"),1200,860);
        await RunAsync(() => SwitchBotAsync(previous));
        if (!_online || _settings.S("Platform") == "qq") throw new InvalidOperationException("QQ management disturbed the running WeCom fixture.");
    }
}
