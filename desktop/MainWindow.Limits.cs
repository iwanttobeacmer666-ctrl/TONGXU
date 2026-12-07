using System.Globalization;
using System.Text.Json.Nodes;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;

namespace Tongxu.Desktop;

public partial class MainWindow
{
    async Task EditTaskLimitsAsync()
    {
        var group = Selected(_memberGroup);
        if (group == "") return;
        var client = Client;
        var reply = await client.SendAsync(new() { ["Action"] = "limits-get", ["Group"] = group });
        if (!reply.B("Success") || reply["Limits"] is not JsonObject limits)
        {
            Notice(reply.S("Message"), true);
            return;
        }
        var edit = ShowTaskLimits(group, limits);
        if (edit == null) return;
        var saved = await client.SendAsync(new()
        {
            ["Action"] = "limits-save", ["Group"] = group, ["Version"] = reply.S("Version"),
            ["BotLimits"] = edit.Value.Bot, ["GroupLimits"] = edit.Value.Group
        });
        await RefreshCoreAsync(false);
        Notice(!saved.B("Success") ? saved.S("Message") :
            Localization.T(saved.B("Online") ? "后端已确认操作完成。" : "已保存，下次启动服务生效。"), !saved.B("Success"));
    }

    (JsonObject Bot, JsonObject Group)? ShowTaskLimits(string group, JsonObject limits)
    {
        var dialog = new Window
        {
            Owner = this, Title = Localization.T("任务限额"), Width = 660, SizeToContent = SizeToContent.Height,
            ResizeMode = ResizeMode.NoResize, WindowStartupLocation = WindowStartupLocation.CenterOwner
        };
        Localization.ApplyTo(dialog);
        var content = V();
        content.Margin = new Thickness(24);
        var caption = T("机器人限额留空使用默认值，群限额留空继承机器人设置。实际群限额同时受机器人和平台上限约束。", 12, muted: true);
        caption.TextWrapping = TextWrapping.Wrap;
        content.Children.Add(caption);
        content.Children.Add(new TextBlock { Text = group, Margin = new Thickness(0, 2, 0, 14), TextWrapping = TextWrapping.Wrap });
        var table = new Grid();
        table.ColumnDefinitions.Add(new() { Width = new GridLength(1, GridUnitType.Star) });
        table.ColumnDefinitions.Add(new() { Width = new GridLength(150) });
        table.ColumnDefinitions.Add(new() { Width = new GridLength(150) });
        table.RowDefinitions.Add(new() { Height = GridLength.Auto });
        void Add(UIElement element, int row, int column)
        {
            Grid.SetRow(element, row);
            Grid.SetColumn(element, column);
            table.Children.Add(element);
        }
        Add(T("机器人总上限", bold: true), 0, 1);
        Add(T("当前群配额", bold: true), 0, 2);
        var fields = new (string Key, string Label)[]
        {
            ("AttachmentMiB", "每条消息附件总量（MiB）"), ("Attachments", "每条消息附件数"),
            ("Downloads", "附件下载并发（消息数）"), ("Running", "任务执行并发"),
            ("Tasks", "未结束任务数"), ("MemberTasks", "普通成员未结束任务数"),
            ("TimeoutSeconds", "任务执行超时（秒）")
        };
        var inputs = new List<(string Key, TextBox Bot, int BotMax, TextBox Group, int GroupMax)>();
        int Read(string section, string key) => limits[section]?[key]?.GetValue<int>() ?? 0;
        foreach (var (key, label) in fields)
        {
            var maximum = Read("Maximum", key);
            var groupMax = key == "AttachmentMiB" ? limits["GroupAttachmentMaxMiB"]!.GetValue<int>() : maximum;
            var row = table.RowDefinitions.Count;
            table.RowDefinitions.Add(new() { Height = GridLength.Auto });
            var title = T(label, 12);
            title.VerticalAlignment = VerticalAlignment.Center;
            Add(title, row, 0);
            TextBox Number(string section, int max, string name)
            {
                var value = Read(section, key);
                var box = new TextBox
                {
                    Text = value == 0 ? "" : value.ToString(CultureInfo.InvariantCulture),
                    ToolTip = $"1–{max}", MaxLength = 3, Margin = new Thickness(0, 0, 12, 6)
                };
                AutomationProperties.SetName(box, Localization.T(name) + " " + Localization.T(label));
                return box;
            }
            var bot = Number("Bot", maximum, "机器人总上限");
            var local = Number("Group", groupMax, "当前群配额");
            Add(bot, row, 1);
            Add(local, row, 2);
            var hint = new TextBlock
            {
                Text = Localization.F($"默认 {Read("Defaults", key)} · 可填 1–{maximum} / 1–{groupMax}"),
                FontSize = 11, Foreground = Brush("#6B7771"), Margin = new Thickness(0, 0, 0, 8)
            };
            table.RowDefinitions.Add(new() { Height = GridLength.Auto });
            Add(hint, row + 1, 0);
            inputs.Add((key, bot, maximum, local, groupMax));
        }
        content.Children.Add(table);
        var error = new TextBlock { Foreground = Brush("#AA3A3A"), Margin = new Thickness(0, 4, 0, 6), TextWrapping = TextWrapping.Wrap };
        content.Children.Add(error);
        var buttons = H();
        var save = new Button { Content = Localization.T("保存"), Style = (Style)FindResource("Primary"), IsDefault = true };
        buttons.Children.Add(save);
        buttons.Children.Add(new Button { Content = Localization.T("取消"), IsCancel = true });
        content.Children.Add(buttons);
        (JsonObject Bot, JsonObject Group)? result = null;
        static bool Value(TextBox input, int max, out int value)
        {
            value = 0;
            return string.IsNullOrWhiteSpace(input.Text) ||
                int.TryParse(input.Text.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, out value) && value >= 1 && value <= max;
        }
        save.Click += (_, _) =>
        {
            var bot = new JsonObject();
            var local = new JsonObject();
            foreach (var input in inputs)
            {
                if (!Value(input.Bot, input.BotMax, out var botValue))
                {
                    error.Text = Localization.T("请输入范围内的整数，或留空。");
                    input.Bot.Focus();
                    return;
                }
                if (!Value(input.Group, input.GroupMax, out var localValue))
                {
                    error.Text = Localization.T("请输入范围内的整数，或留空。");
                    input.Group.Focus();
                    return;
                }
                bot[input.Key] = botValue;
                local[input.Key] = localValue;
            }
            result = (bot, local);
            dialog.DialogResult = true;
        };
        WindowCaption.Attach(dialog, new ScrollViewer
        {
            Content = content, MaxHeight = Math.Max(300, SystemParameters.WorkArea.Height - 100),
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto
        });
        return dialog.ShowDialog() == true ? result : null;
    }
}
