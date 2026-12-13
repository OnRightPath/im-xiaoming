package io.github.onrightpath.imxiaoming;

import android.content.ClipData;
import android.content.ContentResolver;
import android.content.ContentValues;
import android.content.Intent;
import android.graphics.Color;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.provider.MediaStore;
import android.text.TextUtils;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.MimeTypeMap;
import android.webkit.URLUtil;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.ProgressBar;
import android.widget.TextView;
import android.widget.Toast;

import androidx.activity.result.ActivityResultLauncher;
import androidx.activity.result.contract.ActivityResultContracts;
import androidx.annotation.NonNull;
import androidx.annotation.Nullable;
import androidx.appcompat.app.AppCompatActivity;
import androidx.core.graphics.Insets;
import androidx.core.view.ViewCompat;
import androidx.core.view.WindowCompat;
import androidx.core.view.WindowInsetsCompat;
import androidx.core.view.WindowInsetsControllerCompat;

import com.google.android.material.dialog.MaterialAlertDialogBuilder;

import org.json.JSONObject;
import org.mozilla.geckoview.AllowOrDeny;
import org.mozilla.geckoview.GeckoResult;
import org.mozilla.geckoview.GeckoRuntime;
import org.mozilla.geckoview.GeckoRuntimeSettings;
import org.mozilla.geckoview.GeckoSession;
import org.mozilla.geckoview.GeckoView;
import org.mozilla.geckoview.WebExtension;
import org.mozilla.geckoview.WebRequestError;
import org.mozilla.geckoview.WebResponse;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashSet;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

public abstract class GeckoHostActivity extends AppCompatActivity {
    private static final String NATIVE_APP_NAME = "imxBridge";
    private static final ExecutorService DOWNLOAD_EXECUTOR = Executors.newCachedThreadPool();

    protected FrameLayout rootContainer;
    protected GeckoView geckoView;
    protected ProgressBar topProgress;
    protected View errorOverlay;
    protected TextView errorDetail;

    protected GeckoSession session;
    protected boolean canGoBack = false;
    protected String currentUri = null;

    protected int safeTopDp = 0;
    protected int safeBottomDp = 0;
    protected int safeLeftDp = 0;
    protected int safeRightDp = 0;

    @Nullable
    private WebExtension.Port activeBridgePort;
    @Nullable
    private Runnable pendingBackFallback;

    @Nullable
    private GeckoSession.PromptDelegate.FilePrompt pendingFilePrompt;
    @Nullable
    private GeckoResult<GeckoSession.PromptDelegate.PromptResponse> pendingFileResult;
    @Nullable
    private GeckoSession.PermissionDelegate.Callback pendingAndroidPermCallback;

    private final ActivityResultLauncher<Intent> filePickerLauncher =
            registerForActivityResult(new ActivityResultContracts.StartActivityForResult(), result -> {
                GeckoSession.PromptDelegate.FilePrompt prompt = pendingFilePrompt;
                GeckoResult<GeckoSession.PromptDelegate.PromptResponse> res = pendingFileResult;
                pendingFilePrompt = null;
                pendingFileResult = null;
                if (prompt == null || res == null || prompt.isComplete()) return;

                if (result.getResultCode() == RESULT_OK && result.getData() != null) {
                    Intent data = result.getData();
                    ClipData clip = data.getClipData();
                    if (clip != null && clip.getItemCount() > 0) {
                        Uri[] uris = new Uri[clip.getItemCount()];
                        for (int i = 0; i < clip.getItemCount(); i++) {
                            uris[i] = clip.getItemAt(i).getUri();
                        }
                        res.complete(prompt.confirm(this, uris));
                        return;
                    }
                    if (data.getData() != null) {
                        res.complete(prompt.confirm(this, data.getData()));
                        return;
                    }
                }
                res.complete(prompt.dismiss());
            });

    private final ActivityResultLauncher<String[]> runtimePermLauncher =
            registerForActivityResult(new ActivityResultContracts.RequestMultiplePermissions(), grants -> {
                GeckoSession.PermissionDelegate.Callback cb = pendingAndroidPermCallback;
                pendingAndroidPermCallback = null;
                if (cb == null) return;
                boolean allGranted = !grants.isEmpty();
                for (Boolean granted : grants.values()) {
                    if (!Boolean.TRUE.equals(granted)) {
                        allGranted = false;
                        break;
                    }
                }
                if (allGranted) {
                    cb.grant();
                } else {
                    cb.reject();
                }
            });

    @Override
    protected void onCreate(@Nullable Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        WindowCompat.setDecorFitsSystemWindows(getWindow(), false);
        setContentView(R.layout.activity_gecko_host);

        rootContainer = findViewById(R.id.rootContainer);
        geckoView = findViewById(R.id.geckoView);
        topProgress = findViewById(R.id.topProgress);
        errorOverlay = findViewById(R.id.errorOverlay);
        errorDetail = findViewById(R.id.errorDetail);

        findViewById(R.id.btnRetry).setOnClickListener(v -> reloadTarget());
        findViewById(R.id.btnSwitchServer).setOnClickListener(v -> showServerSettings());

        String initialTheme = AppConfig.getLastTheme(this);
        applyThemeChrome(initialTheme);
        geckoView.coverUntilFirstPaint(Color.parseColor("dark".equals(initialTheme) ? "#141B25" : "#DAE2ED"));

        setupEdgeToEdgeInsets();
        initGeckoSession();
    }

    @Nullable
    protected GeckoSession takePrecreatedSession() {
        return null;
    }

    @NonNull
    protected abstract String resolveInitialUrl();

    private void initGeckoSession() {
        GeckoRuntime runtime = GeckoRuntimeHolder.getRuntime(this);
        GeckoSession existing = takePrecreatedSession();
        boolean adopted = (existing != null);

        session = adopted ? existing : new GeckoSession();
        attachDelegates(session);
        if (!session.isOpen()) {
            session.open(runtime);
        }
        geckoView.setSession(session);
        attachBridgeExtension(session);

        if (!adopted) {
            String initialUrl = resolveInitialUrl();
            loadUriClean(initialUrl);
        }
    }

    private void attachDelegates(@NonNull GeckoSession s) {
        s.setNavigationDelegate(new IMNavigationDelegate());
        s.setProgressDelegate(new IMProgressDelegate());
        s.setContentDelegate(new IMContentDelegate());
        s.setPromptDelegate(new IMPromptDelegate());
        s.setPermissionDelegate(new IMPermissionDelegate());
    }

    private void attachBridgeExtension(@NonNull GeckoSession s) {
        GeckoRuntimeHolder.getBridgeExtension(this).accept(ext -> {
            if (ext == null || isFinishing() || isDestroyed()) return;
            s.getWebExtensionController().setMessageDelegate(ext, new WebExtension.MessageDelegate() {
                @Override
                public void onConnect(@NonNull WebExtension.Port port) {
                    if (session != s || !port.sender.isTopLevel() || !isServerOrigin(port.sender.url)) {
                        port.disconnect();
                        return;
                    }
                    if (activeBridgePort != null) activeBridgePort.disconnect();
                    activeBridgePort = port;
                    port.setDelegate(new WebExtension.PortDelegate() {
                        @Override
                        public void onPortMessage(@NonNull Object message, @NonNull WebExtension.Port p) {
                            if (p == activeBridgePort && isServerOrigin(p.sender.url)) handleBridgeMessage(message);
                        }

                        @Override
                        public void onDisconnect(@NonNull WebExtension.Port p) {
                            if (activeBridgePort == p) {
                                activeBridgePort = null;
                            }
                        }
                    });
                    pushInsetsToWeb();
                }
            }, NATIVE_APP_NAME);
        });
    }

    private void handleBridgeMessage(@NonNull Object message) {
        if (!(message instanceof JSONObject json)) return;
        String type = json.optString("type", "");
        switch (type) {
            case "ready":
                pushInsetsToWeb();
                break;
            case "theme": {
                String value = json.optString("value", "light");
                runOnUiThread(() -> {
                    AppConfig.setLastTheme(this, value);
                    applyThemeChrome(value);
                });
                break;
            }
            case "openSettings":
                runOnUiThread(this::showServerSettings);
                break;
            case "backResult": {
                boolean handled = json.optBoolean("handled", false);
                Runnable fallback = pendingBackFallback;
                pendingBackFallback = null;
                if (!handled && fallback != null) {
                    runOnUiThread(fallback);
                }
                break;
            }
            default:
                break;
        }
    }

    protected void tryCloseOverlayThen(@NonNull Runnable fallback) {
        WebExtension.Port port = activeBridgePort;
        if (port == null) {
            fallback.run();
            return;
        }
        pendingBackFallback = fallback;
        try {
            JSONObject msg = new JSONObject();
            msg.put("type", "tryCloseOverlay");
            port.postMessage(msg);
            rootContainer.postDelayed(() -> {
                Runnable stillPending = pendingBackFallback;
                if (stillPending == fallback) {
                    pendingBackFallback = null;
                    stillPending.run();
                }
            }, 220);
        } catch (Exception e) {
            pendingBackFallback = null;
            fallback.run();
        }
    }

    protected void loadUriClean(@NonNull String url) {
        currentUri = url;
        errorOverlay.setVisibility(View.GONE);
        if (session != null) {
            session.loadUri(url);
        }
    }

    protected void reloadTarget() {
        errorOverlay.setVisibility(View.GONE);
        String target = !TextUtils.isEmpty(currentUri) ? currentUri : AppConfig.getServerUrl(this);
        if (session != null) {
            if (!session.isOpen()) {
                session.open(GeckoRuntimeHolder.getRuntime(this));
            }
            session.loadUri(target);
        }
    }

    protected void showServerSettings() {
        ServerSettingsDialog.show(this, this::loadUriClean);
    }

    private void setupEdgeToEdgeInsets() {
        final float density = getResources().getDisplayMetrics().density;
        ViewCompat.setOnApplyWindowInsetsListener(rootContainer, (v, insets) -> {
            Insets sysBars = insets.getInsets(
                    WindowInsetsCompat.Type.systemBars() | WindowInsetsCompat.Type.displayCutout()
            );
            Insets ime = insets.getInsets(WindowInsetsCompat.Type.ime());

            boolean imeVisible = ime.bottom > sysBars.bottom;
            int containerBottomPad = imeVisible ? ime.bottom : 0;
            if (rootContainer.getPaddingBottom() != containerBottomPad) {
                rootContainer.setPadding(0, 0, 0, containerBottomPad);
            }

            safeTopDp = Math.round(sysBars.top / density);
            safeBottomDp = imeVisible ? 0 : Math.round(sysBars.bottom / density);
            safeLeftDp = Math.round(sysBars.left / density);
            safeRightDp = Math.round(sysBars.right / density);

            if (topProgress.getLayoutParams() instanceof ViewGroup.MarginLayoutParams lp) {
                if (lp.topMargin != sysBars.top) {
                    lp.topMargin = sysBars.top;
                    topProgress.setLayoutParams(lp);
                }
            }

            pushInsetsToWeb();
            return insets;
        });
        ViewCompat.requestApplyInsets(rootContainer);
    }

    protected void pushInsetsToWeb() {
        WebExtension.Port port = activeBridgePort;
        if (port == null) return;
        try {
            JSONObject msg = new JSONObject();
            msg.put("type", "insets");
            msg.put("top", safeTopDp);
            msg.put("bottom", safeBottomDp);
            msg.put("left", safeLeftDp);
            msg.put("right", safeRightDp);
            port.postMessage(msg);
        } catch (Exception ignored) {}
    }

    protected void applyThemeChrome(@NonNull String theme) {
        boolean isDark = "dark".equals(theme);
        int bgColor = Color.parseColor(isDark ? "#141B25" : "#DAE2ED");
        rootContainer.setBackgroundColor(bgColor);
        errorOverlay.setBackgroundColor(bgColor);

        GeckoRuntimeHolder.getRuntime(this).getSettings().setPreferredColorScheme(
                isDark ? GeckoRuntimeSettings.COLOR_SCHEME_DARK : GeckoRuntimeSettings.COLOR_SCHEME_LIGHT
        );

        getWindow().setStatusBarColor(Color.TRANSPARENT);
        getWindow().setNavigationBarColor(Color.TRANSPARENT);
        WindowInsetsControllerCompat controller =
                WindowCompat.getInsetsController(getWindow(), getWindow().getDecorView());
        controller.setAppearanceLightStatusBars(!isDark);
        controller.setAppearanceLightNavigationBars(!isDark);
    }

    private static int effectivePort(java.net.URI uri) {
        if (uri.getPort() != -1) return uri.getPort();
        return "https".equalsIgnoreCase(uri.getScheme()) ? 443 : 80;
    }

    private boolean isServerOrigin(@Nullable String url) {
        if (url == null) return false;
        try {
            java.net.URI server = java.net.URI.create(AppConfig.getServerUrl(this));
            java.net.URI target = java.net.URI.create(url);
            return server.getHost() != null && server.getHost().equalsIgnoreCase(target.getHost())
                    && server.getScheme().equalsIgnoreCase(target.getScheme())
                    && effectivePort(server) == effectivePort(target);
        } catch (IllegalArgumentException e) {
            return false;
        }
    }

    protected void openExternally(@NonNull Uri uri) {
        try {
            startActivity(new Intent(Intent.ACTION_VIEW, uri));
        } catch (Exception e) {
            Toast.makeText(this, "未找到可打开此链接的应用", Toast.LENGTH_SHORT).show();
        }
    }

    private void handleDownloadResponse(@NonNull WebResponse response) {
        InputStream body = response.body;
        if (body == null) {
            if (!TextUtils.isEmpty(response.uri)) {
                openExternally(Uri.parse(response.uri));
            }
            return;
        }
        String cd = headerIgnoreCase(response.headers, "content-disposition");
        String ct = headerIgnoreCase(response.headers, "content-type");
        String filename = extractFilename(response.uri, cd, ct);
        String mime = !TextUtils.isEmpty(ct) ? ct.split(";")[0].trim() : "application/octet-stream";

        Toast.makeText(this, "正在下载 " + filename, Toast.LENGTH_SHORT).show();
        DOWNLOAD_EXECUTOR.execute(() -> {
            try (InputStream in = body) {
                saveStreamToDownloads(in, filename, mime);
                runOnUiThread(() -> Toast.makeText(this, "已保存到下载目录：" + filename, Toast.LENGTH_LONG).show());
            } catch (Exception e) {
                runOnUiThread(() -> Toast.makeText(this, "下载失败：" + e.getMessage(), Toast.LENGTH_LONG).show());
            }
        });
    }

    private void saveStreamToDownloads(@NonNull InputStream in, @NonNull String filename, @NonNull String mimeType) throws IOException {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            ContentResolver resolver = getContentResolver();
            ContentValues values = new ContentValues();
            values.put(MediaStore.Downloads.DISPLAY_NAME, filename);
            values.put(MediaStore.Downloads.MIME_TYPE, mimeType);
            values.put(MediaStore.Downloads.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS);
            values.put(MediaStore.Downloads.IS_PENDING, 1);

            Uri itemUri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values);
            if (itemUri == null) throw new IOException("无法创建下载文件");
            try (OutputStream out = resolver.openOutputStream(itemUri)) {
                if (out == null) throw new IOException("无法写入下载文件");
                byte[] buf = new byte[16 * 1024];
                int n;
                while ((n = in.read(buf)) != -1) {
                    out.write(buf, 0, n);
                }
            } catch (IOException e) {
                resolver.delete(itemUri, null, null);
                throw e;
            }
            ContentValues done = new ContentValues();
            done.put(MediaStore.Downloads.IS_PENDING, 0);
            resolver.update(itemUri, done, null, null);
        } else {
            File dir = Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS);
            if (!dir.exists()) {
                //noinspection ResultOfMethodCallIgnored
                dir.mkdirs();
            }
            File dest = new File(dir, filename);
            if (!dest.createNewFile()) {
                dest = File.createTempFile("imx-", "-" + filename, dir);
            }
            try (FileOutputStream out = new FileOutputStream(dest)) {
                byte[] buf = new byte[16 * 1024];
                int n;
                while ((n = in.read(buf)) != -1) {
                    out.write(buf, 0, n);
                }
            } catch (IOException e) {
                dest.delete();
                throw e;
            }
        }
    }

    @Nullable
    private static String headerIgnoreCase(@Nullable Map<String, String> headers, @NonNull String key) {
        if (headers == null) return null;
        for (Map.Entry<String, String> e : headers.entrySet()) {
            if (e.getKey() != null && e.getKey().equalsIgnoreCase(key)) {
                return e.getValue();
            }
        }
        return null;
    }

    @NonNull
    private static String extractFilename(@Nullable String url, @Nullable String contentDisposition, @Nullable String mimetype) {
        if (!TextUtils.isEmpty(contentDisposition)) {
            Matcher utf8 = Pattern.compile("filename\\*=UTF-8''([^;\\s]+)", Pattern.CASE_INSENSITIVE)
                    .matcher(contentDisposition);
            if (utf8.find()) {
                try {
                    String decoded = URLDecoder.decode(utf8.group(1), StandardCharsets.UTF_8.name());
                    if (!TextUtils.isEmpty(decoded)) return sanitizeFilename(decoded);
                } catch (Exception ignored) {}
            }
            Matcher quoted = Pattern.compile("filename=\"([^\"]+)\"", Pattern.CASE_INSENSITIVE)
                    .matcher(contentDisposition);
            if (quoted.find()) {
                String name = quoted.group(1);
                if (!TextUtils.isEmpty(name)) return sanitizeFilename(name);
            }
        }
        String guessed = URLUtil.guessFileName(url != null ? url : "", contentDisposition, mimetype);
        return sanitizeFilename(TextUtils.isEmpty(guessed) ? "download" : guessed);
    }

    @NonNull
    private static String sanitizeFilename(@NonNull String name) {
        String cleaned = name.replace('/', '_').replace('\\', '_').replace(':', '_').trim();
        return cleaned.isEmpty() || ".".equals(cleaned) || "..".equals(cleaned) ? "download" : cleaned;
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (session != null) {
            session.setActive(true);
            pushInsetsToWeb();
        }
    }

    @Override
    protected void onPause() {
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        pendingBackFallback = null;
        if (activeBridgePort != null) {
            activeBridgePort.disconnect();
            activeBridgePort = null;
        }
        if (pendingFileResult != null && pendingFilePrompt != null) {
            if (!pendingFilePrompt.isComplete()) pendingFileResult.complete(pendingFilePrompt.dismiss());
            pendingFileResult = null;
            pendingFilePrompt = null;
        }
        if (pendingAndroidPermCallback != null) {
            pendingAndroidPermCallback.reject();
            pendingAndroidPermCallback = null;
        }
        if (geckoView != null) {
            geckoView.releaseSession();
        }
        if (session != null) {
            session.close();
            session = null;
        }
        super.onDestroy();
    }

    // MARK: - GeckoSession Delegates

    private final class IMNavigationDelegate implements GeckoSession.NavigationDelegate {
        @Override
        public void onCanGoBack(@NonNull GeckoSession s, boolean canBack) {
            canGoBack = canBack;
        }

        @Override
        public void onLocationChange(
                @NonNull GeckoSession s,
                @Nullable String url,
                @NonNull java.util.List<GeckoSession.PermissionDelegate.ContentPermission> perms,
                @NonNull Boolean hasUserGesture
        ) {
            if (!TextUtils.isEmpty(url) && !url.startsWith("about:") && !url.startsWith("data:")) {
                currentUri = url;
            }
        }

        @Nullable
        @Override
        public GeckoResult<AllowOrDeny> onLoadRequest(
                @NonNull GeckoSession s,
                @NonNull LoadRequest request
        ) {
            String uriStr = request.uri;
            if (TextUtils.isEmpty(uriStr)) {
                return GeckoResult.fromValue(AllowOrDeny.ALLOW);
            }
            Uri uri = Uri.parse(uriStr);
            String scheme = uri.getScheme() != null ? uri.getScheme().toLowerCase() : "";

            if ("mailto".equals(scheme) || "tel".equals(scheme)) {
                openExternally(uri);
                return GeckoResult.fromValue(AllowOrDeny.DENY);
            }
            if (!"http".equals(scheme) && !"https".equals(scheme)
                    && !"about".equals(scheme) && !"blob".equals(scheme) && !"data".equals(scheme)) {
                openExternally(uri);
                return GeckoResult.fromValue(AllowOrDeny.DENY);
            }
            if (("http".equals(scheme) || "https".equals(scheme)) && !isServerOrigin(uriStr)) {
                if (request.target == TARGET_WINDOW_NEW || (request.hasUserGesture && !request.isRedirect)) {
                    openExternally(uri);
                    return GeckoResult.fromValue(AllowOrDeny.DENY);
                }
            }
            return GeckoResult.fromValue(AllowOrDeny.ALLOW);
        }

        @Nullable
        @Override
        public GeckoResult<GeckoSession> onNewSession(@NonNull GeckoSession s, @NonNull String uri) {
            if (!TextUtils.isEmpty(uri)
                    && (uri.startsWith("http://") || uri.startsWith("https://"))
                    && !isServerOrigin(uri)) {
                openExternally(Uri.parse(uri));
                return GeckoResult.fromValue(null);
            }
            GeckoSession child = new GeckoSession();
            String token = GeckoRuntimeHolder.stashPendingSession(child);
            Intent intent = new Intent(GeckoHostActivity.this, ChildGeckoActivity.class);
            intent.putExtra(ChildGeckoActivity.EXTRA_SESSION_TOKEN, token);
            intent.putExtra(ChildGeckoActivity.EXTRA_URL, uri);
            startActivity(intent);
            return GeckoResult.fromValue(child);
        }

        @Nullable
        @Override
        public GeckoResult<String> onLoadError(
                @NonNull GeckoSession s,
                @Nullable String uri,
                @NonNull WebRequestError error
        ) {
            runOnUiThread(() -> {
                String target = !TextUtils.isEmpty(uri) ? uri : AppConfig.getServerUrl(GeckoHostActivity.this);
                errorDetail.setText(target + "\n网络错误码：" + error.code + " · 类别 " + error.category);
                errorOverlay.setVisibility(View.VISIBLE);
            });
            return GeckoResult.fromValue("data:text/html,<html><body style='margin:0;background:transparent'></body></html>");
        }
    }

    private final class IMProgressDelegate implements GeckoSession.ProgressDelegate {
        @Override
        public void onPageStart(@NonNull GeckoSession s, @NonNull String url) {
            if (!url.startsWith("data:")) {
                errorOverlay.setVisibility(View.GONE);
            }
        }

        @Override
        public void onProgressChange(@NonNull GeckoSession s, int progress) {
            if (progress > 0 && progress < 100) {
                topProgress.setVisibility(View.VISIBLE);
                topProgress.setProgress(progress);
            } else {
                topProgress.setVisibility(View.GONE);
            }
        }

        @Override
        public void onPageStop(@NonNull GeckoSession s, boolean success) {
            topProgress.setVisibility(View.GONE);
            pushInsetsToWeb();
        }
    }

    private final class IMContentDelegate implements GeckoSession.ContentDelegate {
        @Override
        public void onExternalResponse(@NonNull GeckoSession s, @NonNull WebResponse response) {
            handleDownloadResponse(response);
        }

        @Override
        public void onCloseRequest(@NonNull GeckoSession s) {
            if (!(GeckoHostActivity.this instanceof MainActivity)) {
                finish();
            }
        }

        @Override
        public void onCrash(@NonNull GeckoSession s) {
            reloadTarget();
        }

        @Override
        public void onKill(@NonNull GeckoSession s) {
            reloadTarget();
        }
    }

    private final class IMPromptDelegate implements GeckoSession.PromptDelegate {
        @Nullable
        @Override
        public GeckoResult<PromptResponse> onAlertPrompt(@NonNull GeckoSession s, @NonNull AlertPrompt prompt) {
            GeckoResult<PromptResponse> res = new GeckoResult<>();
            new MaterialAlertDialogBuilder(GeckoHostActivity.this)
                    .setTitle(R.string.app_name)
                    .setMessage(prompt.message != null ? prompt.message : "")
                    .setPositiveButton("好", (d, w) -> res.complete(prompt.dismiss()))
                    .setOnCancelListener(d -> res.complete(prompt.dismiss()))
                    .show();
            return res;
        }

        @Nullable
        @Override
        public GeckoResult<PromptResponse> onButtonPrompt(@NonNull GeckoSession s, @NonNull ButtonPrompt prompt) {
            GeckoResult<PromptResponse> res = new GeckoResult<>();
            new MaterialAlertDialogBuilder(GeckoHostActivity.this)
                    .setTitle("确认操作")
                    .setMessage(prompt.message != null ? prompt.message : "")
                    .setPositiveButton("确定", (d, w) -> res.complete(prompt.confirm(ButtonPrompt.Type.POSITIVE)))
                    .setNegativeButton("取消", (d, w) -> res.complete(prompt.confirm(ButtonPrompt.Type.NEGATIVE)))
                    .setOnCancelListener(d -> res.complete(prompt.dismiss()))
                    .show();
            return res;
        }

        @Nullable
        @Override
        public GeckoResult<PromptResponse> onTextPrompt(@NonNull GeckoSession s, @NonNull TextPrompt prompt) {
            GeckoResult<PromptResponse> res = new GeckoResult<>();
            EditText input = new EditText(GeckoHostActivity.this);
            input.setText(prompt.defaultValue != null ? prompt.defaultValue : "");
            new MaterialAlertDialogBuilder(GeckoHostActivity.this)
                    .setTitle(prompt.message != null ? prompt.message : "请输入")
                    .setView(input)
                    .setPositiveButton("确定", (d, w) -> res.complete(prompt.confirm(input.getText().toString())))
                    .setNegativeButton("取消", (d, w) -> res.complete(prompt.dismiss()))
                    .setOnCancelListener(d -> res.complete(prompt.dismiss()))
                    .show();
            return res;
        }

        @Nullable
        @Override
        public GeckoResult<PromptResponse> onFilePrompt(@NonNull GeckoSession s, @NonNull FilePrompt prompt) {
            GeckoResult<PromptResponse> res = new GeckoResult<>();
            if (pendingFileResult != null) {
                res.complete(prompt.dismiss());
                return res;
            }
            pendingFilePrompt = prompt;
            pendingFileResult = res;

            Intent intent = new Intent(Intent.ACTION_GET_CONTENT);
            intent.addCategory(Intent.CATEGORY_OPENABLE);
            intent.setType("*/*");
            if (prompt.type == FilePrompt.Type.MULTIPLE) {
                intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
            }

            String[] mimes = normalizeMimeTypes(prompt.mimeTypes);
            if (mimes.length == 1) {
                intent.setType(mimes[0]);
            } else if (mimes.length > 1) {
                intent.putExtra(Intent.EXTRA_MIME_TYPES, mimes);
            }

            try {
                filePickerLauncher.launch(Intent.createChooser(intent, "选择文件"));
            } catch (Exception e) {
                pendingFilePrompt = null;
                pendingFileResult = null;
                res.complete(prompt.dismiss());
            }
            return res;
        }

        private String[] normalizeMimeTypes(@Nullable String[] raw) {
            if (raw == null || raw.length == 0) return new String[0];
            Set<String> out = new LinkedHashSet<>();
            for (String item : raw) {
                if (item == null) continue;
                String t = item.trim();
                if (t.isEmpty() || "*/*".equals(t)) return new String[0];
                if (t.contains("/")) {
                    out.add(t);
                } else if (t.startsWith(".")) {
                    String mime = MimeTypeMap.getSingleton().getMimeTypeFromExtension(t.substring(1).toLowerCase());
                    if (mime != null) out.add(mime);
                }
            }
            return out.toArray(new String[0]);
        }
    }

    private final class IMPermissionDelegate implements GeckoSession.PermissionDelegate {
        @Override
        public void onAndroidPermissionsRequest(
                @NonNull GeckoSession s,
                @Nullable String[] permissions,
                @NonNull Callback callback
        ) {
            if (permissions == null || permissions.length == 0) {
                callback.grant();
                return;
            }
            if (pendingAndroidPermCallback != null) {
                callback.reject();
                return;
            }
            pendingAndroidPermCallback = callback;
            runtimePermLauncher.launch(permissions);
        }

        @Nullable
        @Override
        public GeckoResult<Integer> onContentPermissionRequest(
                @NonNull GeckoSession s,
                @NonNull ContentPermission perm
        ) {
            if (isServerOrigin(perm.uri)) {
                return GeckoResult.fromValue(ContentPermission.VALUE_ALLOW);
            }
            return GeckoResult.fromValue(ContentPermission.VALUE_DENY);
        }

        @Override
        public void onMediaPermissionRequest(
                @NonNull GeckoSession s,
                @NonNull String uri,
                @Nullable MediaSource[] video,
                @Nullable MediaSource[] audio,
                @NonNull MediaCallback callback
        ) {
            if (!isServerOrigin(uri)) {
                callback.reject();
                return;
            }
            MediaSource vSel = (video != null && video.length > 0) ? video[0] : null;
            MediaSource aSel = (audio != null && audio.length > 0) ? audio[0] : null;
            callback.grant(vSel, aSel);
        }
    }
}
