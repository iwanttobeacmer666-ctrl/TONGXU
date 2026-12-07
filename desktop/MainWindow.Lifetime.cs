using System.Text.Json.Nodes;
using System.Windows;

namespace Tongxu.Desktop;

public partial class MainWindow
{
    TrayIcon? _tray;
    bool _closePending, _exitPending;

    void OpenFromTray()
    {
        Show();
        if (WindowState == WindowState.Minimized) WindowState = WindowState.Normal;
        Activate();
    }
    bool CloseWithUnconfirmedService()
    {
        // Closing the UI does not prove the service or its tasks have stopped.
        if (MessageBox.Show(this, Localization.T("无法确认后台服务状态。是否仅关闭界面？后台服务和任务可能仍在运行，尚未确认停止。选择“否”返回界面。"),
            Localization.T("关闭"), MessageBoxButton.YesNo, MessageBoxImage.Warning, MessageBoxResult.No) != MessageBoxResult.Yes) return false;
        _closing = true;
        Close();
        return true;
    }
    async Task HandleWindowCloseAsync()
    {
        if (_closePending || _exitPending || _updateInstalling) return;
        if (_updateBusy) { OpenFromTray(); Notice(Localization.T("请先取消更新操作，或等待更新完成。")); return; }
        _closePending = true;
        try
        {
            // Pending launch/commands may still create or stop the service.
            // Keep the UI reachable while their result is unsettled.
            bool keepAlive = _commandPending || _launchers.Values.Any(t => !t.IsCompleted);
            if (!keepAlive)
            {
                foreach (var client in await ReadAllBotClientsAsync())
                {
                    using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(3));
                    var status = await client.SendAsync(new() { ["Action"] = "status" }, timeout.Token);
                    Check(status);
                    if (status.B("Online")) { keepAlive = true; break; }
                }
            }
            if (keepAlive)
            {
                _tray ??= new TrayIcon(this, OpenFromTray, () => _ = ExitFromTrayAsync());
                _tray.Show(); // Only hide after the shell confirms a reachable icon.
                Hide();
            }
            else { _closing = true; Close(); }
        }
        catch (Exception ex)
        {
            OpenFromTray();
            Notice(Localization.T("当前服务状态未确认。") + SafeText.Clean(ex.Message), true);
            CloseWithUnconfirmedService();
        }
        finally { _closePending = false; }
    }
    internal async Task<bool> ExitFromTrayAsync()
    {
        if (_exitPending || _updateBusy) return false;
        _exitPending = true;
        _poll.Stop();
        OpenFromTray();
        _content.IsEnabled = false;
        _progress.Visibility = Visibility.Visible;
        Notice(Localization.T("正在停止后台服务并退出…"));
        await _work.WaitAsync();
        try
        {
            // A startup check may not yet have opened the broker. Continue until
            // both the broker is offline and our launch helper has exited.
            using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(90));
            foreach (var client in await ReadAllBotClientsAsync())
            {
              bool stopSent = false, stopping = false;
              while (true)
              {
                JsonNode status;
                try
                {
                    status = await client.SendAsync(new() { ["Action"] = "status" }, deadline.Token);
                    Check(status);
                }
                catch (Exception) when (!deadline.IsCancellationRequested && (stopSent || stopping || _launchers.GetValueOrDefault(client.InstanceID) is { IsCompleted: false }))
                {
                    // The broker closes before task cleanup releases the service
                    // lock. Retry only the status read, never the stop command.
                    await Task.Delay(250, deadline.Token);
                    continue;
                }
                stopping = status["Status"].S("Service") == "stopping";
                if (!status.B("Online") && _launchers.GetValueOrDefault(client.InstanceID) is not { IsCompleted: false }) break;
                if (status.B("Online") && !stopSent && status["Status"].S("Service") != "stopping")
                {
                    var roster = await client.SendAsync(new() { ["Action"] = "list" }, deadline.Token);
                    Check(roster);
                    var reply = await client.SendAsync(new() { ["Action"] = "service-stop", ["Version"] = roster.S("Version") }, deadline.Token);
                    Check(reply);
                    stopSent = true;
                }
                await Task.Delay(250, deadline.Token);
              }
            }
            _closing = true;
            if (!IsVerification) Close();
            return true;
        }
        catch (Exception ex)
        {
            Notice(Localization.T("退出未完成，请核对服务状态后重试。") + SafeText.Clean(ex.Message), true);
            return CloseWithUnconfirmedService();
        }
        finally
        {
            _work.Release(); _exitPending = false;
            _content.IsEnabled = true; _progress.Visibility = Visibility.Collapsed;
            if (!_closing && !IsVerification) _poll.Start();
        }
    }
}
