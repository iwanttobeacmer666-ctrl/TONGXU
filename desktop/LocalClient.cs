using System.Diagnostics;
using System.IO;
using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;
using System.Windows.Media.Imaging;

namespace Tongxu.Desktop;

public sealed class LocalClient(string root, string instanceID = "legacy")
{
    public string InstanceID { get; } = ValidInstanceID(instanceID);
    static string ValidInstanceID(string value) => value == "legacy" || System.Text.RegularExpressions.Regex.IsMatch(value, "\\A[a-f0-9]{32}\\z") ? value : throw new ArgumentException("Invalid bot instance ID.");
    public string Root { get; } = Path.GetFullPath(root);
    public string Binary => Path.Combine(Root, "bin", "group-assistant.exe");
    public string Runtime => AppPaths.Runtime(Root);
    public string BotDirectory => InstanceID == "legacy" ? Runtime : Path.Combine(AppPaths.DataRoot(Root), "bots", InstanceID);
    public string OperatorSettings => Path.Combine(BotDirectory, InstanceID == "legacy" ? "operator-setup.json" : "config.json");
    public Task<JsonNode> SendAsync(JsonObject request, CancellationToken token = default) => ExecuteAsync(Binary, ["-manage-local", "-operator-settings", OperatorSettings], request, token);
    public Task<JsonNode> SettingsAsync(string action, JsonObject? request = null, CancellationToken token = default) => ExecuteAsync(Shell, ["-NoProfile", "-NonInteractive", "-File", Path.Combine(Root, "Desktop-Operator.ps1"), "-Action", action, "-ProjectRoot", Root, "-InstanceID", InstanceID], request, token);
    public Task<JsonNode> WeComGroupsAsync(JsonObject request, CancellationToken token) => ExecuteAsync(Binary, ["-wecom-chat-groups"], request, token);

    public async Task<bool> AuthorizeWeComAsync(string cli, string config, Action<BitmapImage> showCode, CancellationToken token)
    {
        if (!Path.IsPathFullyQualified(cli) || !Path.IsPathFullyQualified(config) ||
            !Path.GetFileName(cli).Equals("wecom-cli.exe", StringComparison.OrdinalIgnoreCase) || !File.Exists(cli))
            throw new InvalidOperationException(Localization.T("请选择企微 CLI 和授权目录。"));
        Directory.CreateDirectory(config);
        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(token);
        timeout.CancelAfter(TimeSpan.FromMinutes(3));
        var directory = Directory.CreateTempSubdirectory("tongxu-wecom-");
        var codePath = Path.Combine(directory.FullName, "code.png");
        var start = new ProcessStartInfo(cli)
        {
            UseShellExecute = false, CreateNoWindow = true, WorkingDirectory = Root,
            RedirectStandardOutput = true, RedirectStandardError = true,
        };
        start.Environment.Clear();
        foreach (var key in new[] { "SystemRoot", "WINDIR", "TEMP", "TMP", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "ProgramData", "ComSpec", "PATH" })
            if (Environment.GetEnvironmentVariable(key) is { } value) start.Environment[key] = value;
        start.Environment["WECOM_CLI_CONFIG_DIR"] = config;
        foreach (var arg in new[] { "auth", "init", "--noninteractive", "--no-browser", "--output-qrcode", codePath })
            start.ArgumentList.Add(arg);
        try
        {
            using var process = Process.Start(start) ?? throw new InvalidOperationException(Localization.T("无法运行现有本地程序。"));
            var output = ReadAsync(process.StandardOutput, 0, true);
            var errors = ReadAsync(process.StandardError, 0, true);
            try
            {
                var exited = process.WaitForExitAsync(timeout.Token);
                while (!exited.IsCompleted)
                {
                    BitmapImage? code = null;
                    try
                    {
                        using var png = File.OpenRead(codePath);
                        if (png.Length is > 0 and <= 1048576)
                        {
                            code = new BitmapImage();
                            code.BeginInit();
                            code.CacheOption = BitmapCacheOption.OnLoad;
                            code.StreamSource = png;
                            code.EndInit();
                            code.Freeze();
                        }
                    }
                    catch (IOException) { code = null; }
                    catch (FileFormatException) { code = null; }
                    if (code != null) { showCode(code); break; }
                    await Task.Delay(200, timeout.Token);
                }
                await exited;
                await Task.WhenAll(output, errors);
                return process.ExitCode == 0;
            }
            finally
            {
                if (!process.HasExited) { process.Kill(entireProcessTree: true); await process.WaitForExitAsync(); }
            }
        }
        finally
        {
            File.Delete(codePath);
            directory.Delete();
        }
    }
    public Task<JsonNode> BindAsync(JsonObject request, CancellationToken token, Action? ready = null)
    {
        if (ready != null) request["ReportReady"] = true;
        return ExecuteAsync(Shell, ["-NoProfile", "-NonInteractive", "-File", Path.Combine(Root, "Desktop-Operator.ps1"), "-Action", "bind", "-ProjectRoot", Root, "-InstanceID", InstanceID], request, token, TimeSpan.FromSeconds(150), ready);
    }
    public static string Shell => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.System), "WindowsPowerShell", "v1.0", "powershell.exe");
    static async Task<string> ReadAsync(StreamReader reader, int max, bool discard = false, Action? bindingReady = null)
    {
        const string readyMarker = "{\"Ready\":true}";
        var result = new StringBuilder();
        var buffer = new char[4096];
        int n;
        while ((n = await reader.ReadAsync(buffer)) > 0)
        {
            if (!discard && result.Length < max)
                result.Append(buffer, 0, Math.Min(n, max - result.Length));
            if (bindingReady != null && result.Length >= readyMarker.Length)
            {
                if (result.ToString(0, readyMarker.Length) == readyMarker)
                {
                    result.Remove(0, readyMarker.Length);
                    bindingReady();
                }
                bindingReady = null;
            }
        }
        return result.ToString();
    }
    async Task<JsonNode> ExecuteAsync(string exe, string[] args, JsonObject? request, CancellationToken token, TimeSpan? bindingTimeout = null, Action? bindingReady = null)
    {
        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(token);
        timeout.CancelAfter(bindingTimeout ?? TimeSpan.FromSeconds(45));
        using var process = Start(exe, args);
        var stdout = ReadAsync(process.StandardOutput, 262145, bindingReady: bindingReady);
        var stderr = ReadAsync(process.StandardError, 0, true);
        try
        {
            if (request != null)
            {
                var bytes = Encoding.UTF8.GetBytes(request.ToJsonString());
                if (bytes.Length > 65536)
                    throw new InvalidOperationException(Localization.T("本次选择过大，请分批操作。"));
                await process.StandardInput.BaseStream.WriteAsync(bytes, timeout.Token);
            }
            process.StandardInput.Close();
            await process.WaitForExitAsync(timeout.Token);
            await stderr;
            var text = await stdout;
            if (text.Length > 262144)
                throw new InvalidOperationException(Localization.T("响应过大，请缩小范围并刷新核对。"));
            var reply = JsonNode.Parse(text) ?? throw new InvalidOperationException();
            return reply;
        }
        catch (OperationCanceledException) when (bindingTimeout == null) { throw new InvalidOperationException(Localization.T("等待超时或已取消，操作结果尚未确认。请刷新核对，不要直接重复提交。")); }
        catch (JsonException) { throw new InvalidOperationException(Localization.T("未收到可确认的结果。请刷新核对；不会自动重试。")); }
        finally { if (!process.HasExited) process.Kill(entireProcessTree: bindingTimeout != null); }
    }
    Process Start(string exe, string[] args)
    {
        var start = new ProcessStartInfo(exe) { UseShellExecute = false, CreateNoWindow = true, WorkingDirectory = Root, RedirectStandardInput = true, RedirectStandardOutput = true, RedirectStandardError = true, StandardOutputEncoding = new UTF8Encoding(false), StandardErrorEncoding = new UTF8Encoding(false) };
        foreach (var a in args)
            start.ArgumentList.Add(a);
        return Process.Start(start) ?? throw new InvalidOperationException(Localization.T("无法运行现有本地程序。"));
    }
    public async Task<JsonNode> LaunchAsync()
    {
        using var process = Start(Shell, ["-NoProfile", "-NonInteractive", "-File", Path.Combine(Root, "Desktop-Operator.ps1"), "-Action", "launch", "-ProjectRoot", Root, "-InstanceID", InstanceID]);
        process.StandardInput.Close();
        var output = ReadAsync(process.StandardOutput, 262144);
        var errors = ReadAsync(process.StandardError, 0, true);
        await process.WaitForExitAsync();
        await errors;
        try
        {
            return JsonNode.Parse(await output) ?? new JsonObject { ["Success"] = false, ["Message"] = Localization.T("服务退出，未确认清理状态。") };
        }
        catch (JsonException) { return new JsonObject { ["Success"] = false, ["Message"] = Localization.T("启动或退出状态未确认，请刷新核对配置与服务。") }; }
    }
    public void Login()
    {
        var start = new ProcessStartInfo(Shell) { UseShellExecute = true, WorkingDirectory = Root };
        foreach (var arg in new[] { "-NoProfile", "-NoExit", "-File", Path.Combine(Root, "Desktop-Operator.ps1"), "-Action", "login", "-ProjectRoot", Root, "-InstanceID", InstanceID })
            start.ArgumentList.Add(arg);
        Process.Start(start);
    }
}
