using System.Windows;
using System.Windows.Controls;

namespace Tongxu.Desktop;

public sealed class BotCreationWindow : Window
{
    public string BotName { get; private set; } = "";
    public string Platform { get; private set; } = "wecom";
    public BotCreationWindow()
    {
        Title = Localization.T("新增机器人"); Width = 520; SizeToContent = SizeToContent.Height;
        ResizeMode = ResizeMode.NoResize; WindowStartupLocation = WindowStartupLocation.CenterOwner;
        var form = new StackPanel { Margin = new Thickness(28) };
        form.Children.Add(new TextBlock { Text = Localization.T("机器人名称"), Margin = new Thickness(0,0,0,8) });
        var name = new TextBox { MaxLength = 80 }; form.Children.Add(name);
        form.Children.Add(new TextBlock { Text = Localization.T("消息平台"), Margin = new Thickness(0,16,0,8) });
        var platform = new ComboBox { ItemsSource = new[] { new Choice("wecom", Localization.T("企业微信")), new Choice("qq", Localization.T("QQ")), new Choice("feishu", Localization.T("飞书")), new Choice("dingtalk", Localization.T("钉钉")) }, SelectedIndex = 0 };
        form.Children.Add(platform);
        form.Children.Add(new TextBlock { Text = Localization.T("各机器人独立管理，共用当前 Codex 程序和账号。"), TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0,16,0,8) });
        var actions = new StackPanel { Orientation = Orientation.Horizontal, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0,16,0,0) };
        var cancel = new Button { Content = Localization.T("取消"), IsCancel = true };
        var create = new Button { Content = Localization.T("创建并配置"), IsDefault = true, Style = (Style)Application.Current.FindResource("Primary") };
        create.Click += (_,_) => { if (string.IsNullOrWhiteSpace(name.Text)) return; BotName = name.Text.Trim(); Platform = ((Choice)platform.SelectedItem).ID; DialogResult = true; };
        actions.Children.Add(cancel); actions.Children.Add(create); form.Children.Add(actions);
        WindowCaption.Attach(this,form); Loaded += (_,_) => name.Focus();
    }
}
