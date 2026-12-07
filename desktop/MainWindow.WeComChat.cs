using System.Text.Json.Nodes;
using System.Windows;
using System.Windows.Controls;

namespace Tongxu.Desktop;

public partial class MainWindow
{
    void UpdateWeComChatStatus(string platform)
    {
        _wecomChatState.Visibility = platform == "wecom" ? Visibility.Visible : Visibility.Collapsed;
        if (platform != "wecom") return;
        var chat = _settings?["WeComChat"];
        var configured = chat.Rows("Groups").Where(group => group.S("Mode") != "off").ToArray();
        if (_settings.B("PendingRestart"))
        {
            _wecomChatState.Text = Localization.T("设置已保存，待重启生效。");
            return;
        }
        if (configured.Length == 0)
        {
            _wecomChatState.Text = Localization.T("企微上下文 · 仅 @ 时响应");
            return;
        }

        var live = _status.Rows("WeComChat").ToDictionary(group => group.S("Group"));
        _wecomChatState.Text = string.Join("\n", configured.Select(group =>
        {
            var id = group.S("Group");
            var label = group.S("Label") is { Length: > 0 } name ? name : id;
            var status = live.GetValueOrDefault(id);
            var state = status.S("State") switch
            {
                "ready" => Localization.F($"读群正常 · 上次读取 {status.N("Recent")} 条"),
                "group_disabled" => Localization.T("目标群已停用"),
                "permission" => Localization.T("当前企微账号没有读群权限。"),
                "unavailable" => Localization.T("读群或连接不可用"),
                "quota" => Localization.T("发言配额状态不可用"),
                _ when group.S("ReadChatID") == "" => Localization.T("待读群授权或验证"),
                _ => Localization.T("等待读取"),
            };
            var detail = status.S("Event") switch
            {
                "would_reply" => "已生成观察回复",
                "send_attempt" => "已发送接话",
                "draft_failed" => "模型生成失败",
                "send_attempt_failed" => "发送结果未确认",
                _ => "",
            };
            var needsModel = (group.S("Mode") == "reply" || group.B("Preview")) &&
                (chat.S("Model") == "" || chat.S("Agent") != _settings.S("Agent"));
            var line = label + " · " + WeComChatEditor.ModeLabel(group.S("Mode")) + " · " + state;
            if (needsModel || status.B("ModelPending")) line += " · " + Localization.T("请选择接话模型");
            if (detail != "") line += " · " + Localization.T(detail);
            if (status.S("Preview") is { Length: > 0 } preview)
                line += "\n" + Localization.F($"拟回复 · {SafeText.Clean(preview)}");
            return line;
        }));
    }

    async Task EditWeComChatAsync()
    {
        var client = Client;
        var settings = await client.SettingsAsync("read");
        Check(settings);
        if (settings.S("Platform") != "wecom" || !settings.B("HasCredentials"))
            throw new InvalidOperationException(Localization.T("请先保存企微机器人连接配置。"));
        var dialog = new Window
        {
            Title = Localization.T("编辑上下文设置"), Owner = this, Width = 730, Height = 780,
            MinWidth = 540, MinHeight = 500, WindowStartupLocation = WindowStartupLocation.CenterOwner,
        };
        using var closed = new CancellationTokenSource();
        dialog.Closed += (_, _) => closed.Cancel();
        var editor = new WeComChatEditor(dialog, client, settings["WeComChat"],
            () => settings.Rows("WeComChatGroups").Select(group => group.ToString()),
            () => (settings.S("Agent"), ""), closed.Token);
        var layout = new DockPanel { Margin = new Thickness(24) };
        var buttons = H();
        DockPanel.SetDock(buttons, Dock.Bottom);
        layout.Children.Add(buttons);
        var save = new Button { Content = Localization.T("保存"), Style = (Style)FindResource("Primary"), IsDefault = true };
        buttons.Children.Add(save);
        buttons.Children.Add(new Button { Content = Localization.T("取消"), IsCancel = true });
        layout.Children.Add(Scroll(editor));
        WindowCaption.Attach(dialog, layout);
        JsonNode? saved = null;
        save.Click += async (_, _) =>
        {
            if (!editor.TryBuild(out var options, out var error)) { editor.Report(error); return; }
            save.IsEnabled = false;
            try
            {
                var reply = await client.SettingsAsync("save", new() { ["Version"] = settings.S("Version"), ["WeComChat"] = options }, closed.Token);
                if (!reply.B("Success")) { editor.Report(SafeText.Clean(reply.S("Message"))); return; }
                saved = reply;
                dialog.DialogResult = true;
            }
            catch (OperationCanceledException) when (closed.IsCancellationRequested) { }
            catch (Exception ex) { if (!closed.IsCancellationRequested) editor.Report(SafeText.Clean(ex.Message)); }
            finally { save.IsEnabled = true; }
        };
        if (dialog.ShowDialog() != true) return;
        _settings = null;
        await RefreshCoreAsync(true);
        Notice(Localization.T(saved.B("PendingRestart") ? "上下文设置已保存，待重启生效。" : "已保存，下次启动服务生效。"));
    }
}
