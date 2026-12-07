using System.Text.Json.Nodes;
using System.Windows;
using System.Windows.Controls;

namespace Tongxu.Desktop;

public partial class MainWindow
{
    internal async Task VerifyFirstBindingAsync()
    {
        foreach (var platform in new[] { "wecom", "qq", "feishu", "dingtalk" })
        {
            var created = await Client.SettingsAsync("create", new() { ["Name"] = "Binding fixture " + platform, ["Platform"] = platform });
            Check(created);
            var client = new LocalClient(Client.Root, created.S("ID"));
            var settings = await client.SettingsAsync("read");
            Check(settings);
            var dialog = new ConfigurationWindow(client, settings, false);
            try
            {
                var shell = (Grid)dialog.Content;
                var form = (StackPanel)shell.Children.OfType<Grid>()
                    .SelectMany(grid => grid.Children.OfType<ScrollViewer>()).Single().Content;
                var agentChoice = form.Children.OfType<ComboBox>().Single(box => box.Items.Contains("Antigravity (AGY)"));
                var agyOptions = form.Children.OfType<Border>().Single(border => border.Name == "AgyOptions");
                agentChoice.SelectedItem = "Antigravity (AGY)";
                if (agyOptions.Visibility != Visibility.Visible)
                    throw new InvalidOperationException("AGY executable settings were not displayed when selected.");
                agentChoice.SelectedItem = "Codex CLI";
                if (agyOptions.Visibility != Visibility.Collapsed)
                    throw new InvalidOperationException("AGY executable settings were visible for a different engine.");
                var fieldNames = platform switch
                {
                    "wecom" => new[] { Localization.T("新机器人 ID（留空保持）"), Localization.T("首次配置的机主稳定用户 ID"), Localization.T("首次配置的群 ID") },
                    "qq" => [Localization.T("QQ AppID"), Localization.T("管理员 OpenID（/whoami 返回的用户 ID）"), Localization.T("首个群 OpenID（可留空，先启用身份查询）")],
                    "feishu" => ["App ID", Localization.T("首次配置的机主稳定用户 ID"), Localization.T("首次配置的群 ID")],
                    _ => ["Client ID / AppKey", Localization.T("首次配置的机主稳定用户 ID"), Localization.T("首次配置的群 ID")]
                };
                TextBox Field(string label) => (TextBox)form.Children[form.Children.IndexOf(form.Children.OfType<TextBlock>().Single(t => t.Text == label)) + 1];
                var account = Field(fieldNames[0]);
                account.Text = platform == "qq" ? "7654321" : "binding_fixture";
                form.Children.OfType<PasswordBox>().Single().Password = "synthetic-binding-secret";
                if (platform == "dingtalk") Field("RobotCode").Text = "binding_robot";
                var panel = form.Children.OfType<StackPanel>().Single(part => part.Name == "FirstBinding");
                var button = panel.Children.OfType<Button>().Single();
                var command = panel.Children.OfType<TextBox>().Single();
                bool commandWasShown = false;
                command.TextChanged += (_, _) => commandWasShown |= command.Text.StartsWith("/bind ", StringComparison.Ordinal) && command.Text.Length == 14;
                button.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
                if ((platform is "dingtalk" or "feishu") && command.Text.Length != 0)
                    throw new InvalidOperationException("The binding command was shown before the platform connection was ready.");
                var deadline = DateTime.UtcNow.AddSeconds(15);
                while ((string)button.Content == Localization.T("取消绑定") && DateTime.UtcNow < deadline)
                    await Task.Delay(30);
                if (!commandWasShown)
                    throw new InvalidOperationException("The binding command was not displayed.");
                var prefix = platform == "wecom" ? "" : platform + ":" + account.Text + ":";
                if (Field(fieldNames[1]).Text != prefix + "binding-owner" || Field(fieldNames[2]).Text != prefix + "binding-group")
                    throw new InvalidOperationException("The binding did not fill the correct candidate for " + platform + ". " + panel.Children.OfType<TextBlock>().Single().Text);
                if (System.IO.File.Exists(client.OperatorSettings))
                    throw new InvalidOperationException("Binding wrote settings before Save.");
                var save = new JsonObject
                {
                    ["Version"] = "", ["BotID"] = account.Text, ["Secret"] = "synthetic-binding-secret",
                    ["Owner"] = Field(fieldNames[1]).Text, ["FirstGroup"] = Field(fieldNames[2]).Text
                };
                if (platform == "qq")
                    save["QQ"] = new JsonObject { ["Enabled"] = true, ["AppID"] = account.Text, ["Discovery"] = true };
                if (platform == "dingtalk") save["RobotCode"] = "binding_robot";
                Check(await client.SettingsAsync("save", save));
                var saved = await client.SettingsAsync("read");
                Check(saved);
                if (saved.S("Owner") != prefix + "binding-owner")
                    throw new InvalidOperationException("Save lost the bound owner.");
                var duplicate = await Client.SettingsAsync("create", new() { ["Name"] = "Duplicate binding " + platform, ["Platform"] = platform });
                Check(duplicate);
                var duplicateClient = new LocalClient(Client.Root, duplicate.S("ID"));
                var rejected = await duplicateClient.BindAsync(new()
                {
                    ["BotID"] = account.Text, ["Secret"] = "synthetic-binding-secret", ["Code"] = "A1B2C3D4",
                    ["RobotCode"] = platform == "dingtalk" ? "binding_robot" : ""
                }, CancellationToken.None);
                if (rejected.B("Success"))
                    throw new InvalidOperationException("Binding connected a previously configured account.");
                account.Text += "2";
                if (Field(fieldNames[1]).Text != "" || Field(fieldNames[2]).Text != "")
                    throw new InvalidOperationException("Changing the account retained the old binding.");
            }
            finally { dialog.Close(); }
        }
    }

    internal async Task VerifyApplicationBotsAsync(string evidence)
    {
        var previous = Client.InstanceID;
        foreach (var platform in new[] { "feishu", "dingtalk" })
        {
            var created = await Client.SettingsAsync("create", new() { ["Name"] = "测试 " + platform, ["Platform"] = platform }); Check(created);
            var app = new LocalClient(Client.Root, created.S("ID"));
            var saved = await app.SettingsAsync("save", new()
            {
                ["Version"] = "", ["BotID"] = "app_fixture", ["Secret"] = "synthetic-app-secret",
                ["Owner"] = "owner", ["FirstGroup"] = "group",
                ["AgentSettings"] = new JsonObject { ["Model"] = "fixture-model", ["Effort"] = "high", ["Prompt"] = "fixture-prompt" }
            }); Check(saved);
            await RefreshBotRegistryAsync();
            await RunAsync(() => SwitchBotAsync(app.InstanceID));
            if (_settings.S("Platform") != platform || !_settings.B("HasCredentials") || _owner != platform + ":app_fixture:owner" || Selected(_connectionPlatform) != platform || !_startButton.IsEnabled)
                throw new InvalidOperationException("Application desktop configuration did not match its selected platform.");
            var dialog = new ConfigurationWindow(app, _settings!, false);
            DesktopVerification.CaptureElement((FrameworkElement)dialog.Content, System.IO.Path.Combine(evidence, "desktop-" + platform + "-config.png"), 724, 640);
            dialog.Close();
            await MutationAsync(new() { ["Action"] = "add", ["Group"] = "group", ["User"] = "alice" });
            if (!Groups.Any(g => g.S("ID") == platform + ":app_fixture:group" && g.Rows("Members").Any(m => m.S("ID") == platform + ":app_fixture:alice")))
                throw new InvalidOperationException("Application member enrollment lost its app scope.");
            await NavigateAsync(0);
            DesktopVerification.Capture(this, System.IO.Path.Combine(evidence, "desktop-" + platform + "-robot.png"), 1200, 860);
        }
        await RunAsync(() => SwitchBotAsync(previous));
        if (!_online) throw new InvalidOperationException("Application bot configuration disturbed the running fixture.");
    }
}
