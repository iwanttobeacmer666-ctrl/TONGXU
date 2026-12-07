using System.Text.Json.Nodes;
using System.Windows;
using System.Windows.Controls;
using Microsoft.Win32;

namespace Tongxu.Desktop;

public sealed class SharedCodexWindow : Window
{
    public SharedCodexWindow(LocalClient client, JsonNode settings, bool claude = false)
    {
        Title = Localization.T(claude ? "共享 Claude Code 设置" : "共享 Codex 设置");
        Width = 740; Height = 480; MinWidth = 600; MinHeight = 400;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        var form = new StackPanel { Margin = new Thickness(28) };
        var scroll = new ScrollViewer { Content = form, VerticalScrollBarVisibility = ScrollBarVisibility.Auto };
        Content = scroll;
        form.Children.Add(new TextBlock { Text = Title, FontSize = 24, FontWeight = FontWeights.SemiBold });
        form.Children.Add(new TextBlock { Text = Localization.T(claude
            ? "同序使用当前 Windows 用户已经登录或配置好的 Claude Code。"
            : "使用 Codex 的机器人共用一个程序和账号。保存前请停止全部机器人。更改登录目录不会搬迁账号或资料；新目录可能需要重新登录。"),
            TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 14, 0, 8) });
        var fields = new Dictionary<string, TextBox>();
        var pathFields = claude
            ? new[] { ("ClaudeCommand", "Claude Code 程序") }
            : new[] { ("CodexCommand", "Codex CLI 程序"), ("CodexHome", "共享 Codex 登录目录") };
        foreach (var (key, label) in pathFields)
        {
            form.Children.Add(new TextBlock { Text = Localization.T(label), Margin = new Thickness(0, 14, 0, 7) });
            var input = new TextBox { Text = settings["Paths"].S(key) };
            fields[key] = input;
            form.Children.Add(input);
            var choose = new Button { Content = Localization.T("选择…"), HorizontalAlignment = HorizontalAlignment.Left, Margin = new Thickness(0, 6, 0, 0) };
            choose.Click += (_, _) =>
            {
                if (key is "CodexCommand" or "ClaudeCommand") { var picker = new OpenFileDialog { Filter = Localization.T("原生程序|*.exe") }; if (picker.ShowDialog(this) == true) input.Text = picker.FileName; }
                else { var picker = new OpenFolderDialog(); if (picker.ShowDialog(this) == true) input.Text = picker.FolderName; }
            };
            form.Children.Add(choose);
        }
        var feedback = new TextBlock { TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 12, 0, 0) };
        form.Children.Add(feedback);
        var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0, 16, 0, 0) };
        var cancel = new Button { Content = Localization.T("取消"), IsCancel = true };
        var save = new Button { Content = Localization.T("验证并保存"), Style = (Style)Application.Current.FindResource("Primary") };
        actions.Children.Add(cancel); actions.Children.Add(save); form.Children.Add(actions);
        bool saving = false;
        Closing += (_, e) => { if (saving) e.Cancel = true; };
        save.Click += async (_, _) =>
        {
            if (saving) return;
            saving = true; save.IsEnabled = false; cancel.IsEnabled = false;
            try
            {
                var paths = new JsonObject();
                if (claude) paths["ClaudeProfile"] = "";
                foreach (var field in fields) paths[field.Key] = field.Value.Text.Trim();
                var reply = await client.SettingsAsync(claude ? "claude-save" : "codex-save", new JsonObject { ["Version"] = settings.S("Version"), ["Paths"] = paths });
                if (!reply.B("Success")) throw new InvalidOperationException(reply.S("Message"));
                saving = false; DialogResult = true;
            }
            catch (Exception ex) { feedback.Text = SafeText.Clean(ex.Message); }
            finally { saving = false; save.IsEnabled = true; cancel.IsEnabled = true; }
        };
        WindowCaption.Attach(this, scroll);
    }
}
