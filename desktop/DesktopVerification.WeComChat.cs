using System.Text.Json.Nodes;
using System.Windows;
using System.Windows.Automation;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Media;

namespace Tongxu.Desktop;

internal static partial class DesktopVerification
{
    static async Task VerifyWeComContextAsync(LocalClient client, JsonNode settings)
    {
        using var lifetime = new CancellationTokenSource(TimeSpan.FromSeconds(30));
        var firstConnection = settings.DeepClone();
        firstConnection["Version"] = "";
        var window = new ConfigurationWindow(client, firstConnection, false);
        var editor = FindWeComControl<WeComChatEditor>(window).Single();
        FindWeComControl<TextBox>(window).Single(box => box.Name == "FirstWeComGroup").Text = "fixture-group";
        FindWeComControl<TextBox>(window).Single(box => box.Name == "OtherWeComGroups").Text = "second-fixture-group";
        var advanced = FindWeComControl<Expander>(editor).Single();
        advanced.ApplyTemplate();
        var header = (ToggleButton)advanced.Template.FindName("HeaderSite", advanced);
        header.ApplyTemplate();
        Assert(header.Template.FindName("Chevron", header) is System.Windows.Shapes.Path &&
            header.Template.FindName("HeaderBackground", header) is Border { Background: SolidColorBrush brush } &&
            brush.Color.A == 0, "themed disclosure header with no white circle");
        var models = Combos("接话模型").Single();
        editor.RaiseEvent(new RoutedEventArgs(FrameworkElement.LoadedEvent));
        await WaitUntil(() => models.Items.Count == 1, "independent model catalog loads without pressing refresh");
        var qr = FindWeComControl<Image>(editor).Single();
        Click("扫码授权");
        await WaitUntil(() => qr.Source != null, "QR rendered in the editor");
        await WaitUntil(() => qr.Source == null && Combos("对应的可读企微群").All(box => box.Items.Count == 3), "authorized group discovery");

        var modes = Combos("本群模式");
        var readers = Combos("对应的可读企微群");
        modes[0].SelectedIndex = 1;
        modes[1].SelectedIndex = 2;
        readers[0].SelectedIndex = 1;
        readers[1].SelectedIndex = 2;
        var verify = FindWeComControl<Button>(editor).Where(button => (string)button.Content == Localization.T("验证本群读权限")).ToArray();
        foreach (var button in verify)
        {
            button.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            await WaitUntil(() => editor.TryBuild(out _, out var error) || error == Localization.T("请先选择接话模型。"), "group permission verification");
        }
        FindWeComControl<CheckBox>(editor).First().IsChecked = true;
        Assert(!editor.TryBuild(out _, out var error) && error == Localization.T("请先选择接话模型。"), "enabled draft requires a reply model");
        models.SelectedIndex = 0;
        Assert(editor.TryBuild(out var options, out error), error);
        var groups = options.Rows("Groups").ToArray();
        Assert(groups.Length == 2 && groups[0].S("Mode") == "observe" && groups[0].S("ReadChatID") == "reader-a" &&
            groups[0].B("Preview") && groups[1].S("Mode") == "reply" && groups[1].S("ReadChatID") == "reader-b",
            "different modes and verified group links");
        Assert(options.S("Model") == "fixture-reply" && options.S("Effort") == "low", "reply-model selection and default effort");
        window.Close();

        void Click(string label) => FindWeComControl<Button>(editor)
            .Single(button => (string)button.Content == Localization.T(label)).RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
        ComboBox[] Combos(string label) => FindWeComControl<ComboBox>(editor)
            .Where(box => (AutomationProperties.GetLabeledBy(box) as TextBlock)?.Text == Localization.T(label)).ToArray();
        async Task WaitUntil(Func<bool> ready, string step)
        {
            while (!ready() && !lifetime.IsCancellationRequested) await Task.Delay(30);
            Assert(ready(), step);
        }
    }

    static IEnumerable<T> FindWeComControl<T>(DependencyObject node) where T : DependencyObject
    {
        if (node is T control) yield return control;
        foreach (var child in LogicalTreeHelper.GetChildren(node).OfType<DependencyObject>())
            foreach (var descendant in FindWeComControl<T>(child))
                yield return descendant;
    }
}
