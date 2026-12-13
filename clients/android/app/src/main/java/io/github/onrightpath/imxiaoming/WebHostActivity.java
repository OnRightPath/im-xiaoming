package io.github.onrightpath.imxiaoming;

import android.Manifest;
import android.annotation.SuppressLint;
import android.app.DownloadManager;
import android.content.ClipData;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.graphics.Color;
import android.net.Uri;
import android.os.Bundle;
import android.os.Environment;
import android.os.Message;
import android.text.TextUtils;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.CookieManager;
import android.webkit.JsPromptResult;
import android.webkit.JsResult;
import android.webkit.MimeTypeMap;
import android.webkit.PermissionRequest;
import android.webkit.URLUtil;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebMessage;
import android.webkit.WebMessagePort;
import android.webkit.WebViewClient;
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
import androidx.core.content.ContextCompat;
import androidx.core.graphics.Insets;
import androidx.core.view.ViewCompat;
import androidx.core.view.WindowCompat;
import androidx.core.view.WindowInsetsCompat;
import androidx.core.view.WindowInsetsControllerCompat;

import com.google.android.material.dialog.MaterialAlertDialogBuilder;

import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

public abstract class WebHostActivity extends AppCompatActivity {
    protected FrameLayout rootContainer;
    protected WebView webView;
    protected ProgressBar topProgress;
    protected View errorOverlay;
    protected TextView errorDetail;

    protected int safeTopDp = 0;
    protected int safeBottomDp = 0;
    protected int safeLeftDp = 0;
    protected int safeRightDp = 0;

    private boolean mainFrameError = false;
    private String lastLoadedUrl = null;

    @Nullable
    private ValueCallback<Uri[]> pendingFileCallback;
    private WebMessagePort bridgePort;
    private int navigation;
    @Nullable
    private PermissionRequest pendingWebPermission;

    private final ActivityResultLauncher<Intent> fileChooserLauncher =
            registerForActivityResult(new ActivityResultContracts.StartActivityForResult(), result -> {
                if (pendingFileCallback == null) return;
                Uri[] uris = null;
                if (result.getResultCode() == RESULT_OK && result.getData() != null) {
                    Intent data = result.getData();
                    ClipData clip = data.getClipData();
                    if (clip != null && clip.getItemCount() > 0) {
                        uris = new Uri[clip.getItemCount()];
                        for (int i = 0; i < clip.getItemCount(); i++) {
                            uris[i] = clip.getItemAt(i).getUri();
                        }
                    } else if (data.getData() != null) {
                        uris = new Uri[]{data.getData()};
                    }
                }
                ValueCallback<Uri[]> callback = pendingFileCallback;
                pendingFileCallback = null;
                callback.onReceiveValue(uris);
            });

    private final ActivityResultLauncher<String[]> runtimePermissionLauncher =
            registerForActivityResult(new ActivityResultContracts.RequestMultiplePermissions(), grants -> {
                PermissionRequest req = pendingWebPermission;
                pendingWebPermission = null;
                if (req == null) return;
                List<String> grantedResources = new ArrayList<>();
                for (String res : req.getResources()) {
                    if (PermissionRequest.RESOURCE_AUDIO_CAPTURE.equals(res)
                            && ContextCompat.checkSelfPermission(this, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
                        grantedResources.add(res);
                    } else if (PermissionRequest.RESOURCE_VIDEO_CAPTURE.equals(res)
                            && ContextCompat.checkSelfPermission(this, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) {
                        grantedResources.add(res);
                    }
                }
                if (!grantedResources.isEmpty()) {
                    req.grant(grantedResources.toArray(new String[0]));
                } else {
                    req.deny();
                }
            });

    @Override
    protected void onCreate(@Nullable Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        WindowCompat.setDecorFitsSystemWindows(getWindow(), false);
        setContentView(R.layout.activity_web_host);

        rootContainer = findViewById(R.id.rootContainer);
        webView = findViewById(R.id.webView);
        topProgress = findViewById(R.id.topProgress);
        errorOverlay = findViewById(R.id.errorOverlay);
        errorDetail = findViewById(R.id.errorDetail);

        findViewById(R.id.btnRetry).setOnClickListener(v -> reloadTarget());
        findViewById(R.id.btnSwitchServer).setOnClickListener(v -> showServerSettings());

        applyThemeChrome(AppConfig.getLastTheme(this));
        setupEdgeToEdgeInsets();
        configureWebView();

        loadUrlClean(resolveInitialUrl());
    }

    @NonNull
    protected abstract String resolveInitialUrl();

    protected void reloadTarget() {
        String target = !TextUtils.isEmpty(lastLoadedUrl) ? lastLoadedUrl : AppConfig.getServerUrl(this);
        loadUrlClean(target);
    }

    protected void loadUrlClean(@NonNull String url) {
        mainFrameError = false;
        lastLoadedUrl = url;
        errorOverlay.setVisibility(View.GONE);
        webView.loadUrl(url);
    }

    protected void showServerSettings() {
        ServerSettingsDialog.show(this, this::loadUrlClean);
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
        if (webView == null) return;
        String js = "window.__cbAndroidApplyInsets && window.__cbAndroidApplyInsets("
                + safeTopDp + "," + safeBottomDp + "," + safeLeftDp + "," + safeRightDp + ");";
        webView.evaluateJavascript(js, null);
    }

    protected void applyThemeChrome(@NonNull String theme) {
        boolean isDark = "dark".equals(theme);
        int bgColor = Color.parseColor(isDark ? "#141B25" : "#DAE2ED");
        rootContainer.setBackgroundColor(bgColor);
        webView.setBackgroundColor(bgColor);
        errorOverlay.setBackgroundColor(bgColor);

        getWindow().setStatusBarColor(Color.TRANSPARENT);
        getWindow().setNavigationBarColor(Color.TRANSPARENT);
        WindowInsetsControllerCompat controller =
                WindowCompat.getInsetsController(getWindow(), getWindow().getDecorView());
        controller.setAppearanceLightStatusBars(!isDark);
        controller.setAppearanceLightNavigationBars(!isDark);
    }

    @SuppressLint("SetJavaScriptEnabled")
    private void configureWebView() {
        CookieManager cm = CookieManager.getInstance();
        cm.setAcceptCookie(true);
        cm.setAcceptThirdPartyCookies(webView, true);

        WebSettings s = webView.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setDatabaseEnabled(true);
        s.setAllowContentAccess(true);
        s.setAllowFileAccess(false);
        s.setJavaScriptCanOpenWindowsAutomatically(true);
        s.setSupportMultipleWindows(true);
        s.setMediaPlaybackRequiresUserGesture(false);
        s.setUseWideViewPort(true);
        s.setLoadWithOverviewMode(true);
        s.setSupportZoom(false);
        s.setBuiltInZoomControls(false);
        s.setDisplayZoomControls(false);
        s.setMixedContentMode(WebSettings.MIXED_CONTENT_COMPATIBILITY_MODE);
        s.setCacheMode(WebSettings.LOAD_DEFAULT);
        s.setUserAgentString(s.getUserAgentString() + " IMXiaomingAndroid/2.1");


        webView.setWebViewClient(new IMWebViewClient());
        webView.setWebChromeClient(new IMWebChromeClient());
        webView.setDownloadListener(this::handleDownload);
    }

    private void handleDownload(String url, String userAgent, String contentDisposition, String mimetype, long contentLength) {
        if (TextUtils.isEmpty(url)) return;
        if (url.startsWith("blob:") || url.startsWith("data:")) {
            Toast.makeText(this, "暂不支持直接下载临时内存链接", Toast.LENGTH_SHORT).show();
            return;
        }
        if (!isServerOrigin(url)) {
            if (URLUtil.isNetworkUrl(url)) openExternally(Uri.parse(url));
            return;
        }
        try {
            DownloadManager dm = (DownloadManager) getSystemService(Context.DOWNLOAD_SERVICE);
            if (dm == null) return;
            DownloadManager.Request req = new DownloadManager.Request(Uri.parse(url));
            String cookies = CookieManager.getInstance().getCookie(url);
            if (!TextUtils.isEmpty(cookies)) {
                req.addRequestHeader("Cookie", cookies);
            }
            if (!TextUtils.isEmpty(userAgent)) {
                req.addRequestHeader("User-Agent", userAgent);
            }
            String filename = extractFilename(url, contentDisposition, mimetype);
            req.setTitle(filename);
            req.setDescription("正在从 im 小明下载");
            req.setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED);
            req.setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS, filename);
            if (!TextUtils.isEmpty(mimetype)) {
                req.setMimeType(mimetype);
            }
            dm.enqueue(req);
            Toast.makeText(this, "开始下载 " + filename, Toast.LENGTH_SHORT).show();
        } catch (Exception e) {
            openExternally(Uri.parse(url));
        }
    }

    @NonNull
    private static String extractFilename(String url, @Nullable String contentDisposition, @Nullable String mimetype) {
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
        String guessed = URLUtil.guessFileName(url, contentDisposition, mimetype);
        return sanitizeFilename(TextUtils.isEmpty(guessed) ? "download" : guessed);
    }

    @NonNull
    private static String sanitizeFilename(@NonNull String name) {
        String cleaned = name.replace('/', '_').replace('\\', '_').replace(':', '_').trim();
        return cleaned.isEmpty() || ".".equals(cleaned) || "..".equals(cleaned) ? "download" : cleaned;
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

    protected void openChildUrl(@NonNull String url) {
        Intent intent = new Intent(this, ChildWebActivity.class);
        intent.putExtra(ChildWebActivity.EXTRA_URL, url);
        startActivity(intent);
    }

    private void closeBridge() {
        navigation++;
        if (bridgePort != null) {
            bridgePort.close();
            bridgePort = null;
        }
    }

    // postWebMessage transfers the port only to the matching top-level origin.
    private void connectBridge(WebView view, String url) {
        if (!isServerOrigin(url) || !isServerOrigin(view.getUrl())) return;
        closeBridge();
        int version = navigation;
        Uri server = Uri.parse(AppConfig.getServerUrl(this));
        Uri origin = new Uri.Builder().scheme(server.getScheme()).encodedAuthority(server.getEncodedAuthority()).build();
        view.evaluateJavascript(WebBridge.buildBootstrapScript(safeTopDp, safeBottomDp, safeLeftDp, safeRightDp), ignored -> {
            if (version != navigation || isDestroyed() || !isServerOrigin(view.getUrl())) return;
            WebMessagePort[] ports = view.createWebMessageChannel();
            bridgePort = ports[0];
            bridgePort.setWebMessageCallback(new WebMessagePort.WebMessageCallback() {
                @Override
                public void onMessage(WebMessagePort port, WebMessage message) {
                    if (port != bridgePort || !isServerOrigin(view.getUrl())) return;
                    String data = message.getData();
                    if ("settings".equals(data)) {
                        showServerSettings();
                    } else if ("dark".equals(data) || "light".equals(data)) {
                        AppConfig.setLastTheme(WebHostActivity.this, data);
                        applyThemeChrome(data);
                    }
                }
            });
            view.postWebMessage(new WebMessage("cbAndroid", new WebMessagePort[]{ports[1]}), origin);
        });
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (webView != null) {
            webView.onResume();
            pushInsetsToWeb();
        }
    }

    @Override
    protected void onPause() {
        super.onPause();
        CookieManager.getInstance().flush();
    }

    @Override
    protected void onDestroy() {
        if (webView != null) {
            closeBridge();
            if (pendingFileCallback != null) {
                pendingFileCallback.onReceiveValue(null);
                pendingFileCallback = null;
            }
            if (pendingWebPermission != null) {
                pendingWebPermission.deny();
                pendingWebPermission = null;
            }
            webView.stopLoading();
            webView.destroy();
        }
        super.onDestroy();
    }

    private final class IMWebViewClient extends WebViewClient {
        @Override
        public void onPageStarted(WebView view, String url, Bitmap favicon) {
            mainFrameError = false;
            lastLoadedUrl = url;
            errorOverlay.setVisibility(View.GONE);
            closeBridge();
        }

        @Override
        public void onPageFinished(WebView view, String url) {
            connectBridge(view, url);
            if (!mainFrameError) {
                errorOverlay.setVisibility(View.GONE);
            }
            CookieManager.getInstance().flush();
        }

        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            Uri uri = request.getUrl();
            if (uri == null) return false;
            String scheme = uri.getScheme() != null ? uri.getScheme().toLowerCase() : "";

            if ("mailto".equals(scheme) || "tel".equals(scheme)) {
                openExternally(uri);
                return true;
            }
            if (!request.isForMainFrame()) {
                return false;
            }
            if (("http".equals(scheme) || "https".equals(scheme)) && !isServerOrigin(uri.toString())) {
                openExternally(uri);
                return true;
            }
            if (!"http".equals(scheme) && !"https".equals(scheme) && !"about".equals(scheme)) {
                openExternally(uri);
                return true;
            }
            return false;
        }

        @Override
        public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
            if (!request.isForMainFrame()) return;
            mainFrameError = true;
            CharSequence desc = error.getDescription();
            String url = request.getUrl() != null ? request.getUrl().toString() : AppConfig.getServerUrl(WebHostActivity.this);
            errorDetail.setText(url + "\n" + (desc != null ? desc.toString() : "网络连接失败"));
            errorOverlay.setVisibility(View.VISIBLE);
        }
    }

    private final class IMWebChromeClient extends WebChromeClient {
        @Override
        public void onProgressChanged(WebView view, int newProgress) {
            if (newProgress > 0 && newProgress < 100) {
                topProgress.setVisibility(View.VISIBLE);
                topProgress.setProgress(newProgress);
            } else {
                topProgress.setVisibility(View.GONE);
            }
        }

        @Override
        public boolean onCreateWindow(WebView view, boolean isDialog, boolean isUserGesture, Message resultMsg) {
            WebView transportView = new WebView(WebHostActivity.this);
            transportView.setWebViewClient(new WebViewClient() {
                @Override
                public boolean shouldOverrideUrlLoading(WebView childView, WebResourceRequest request) {
                    Uri uri = request.getUrl();
                    if (uri != null) {
                        String scheme = uri.getScheme() != null ? uri.getScheme().toLowerCase() : "";
                        if (isServerOrigin(uri.toString())) {
                            openChildUrl(uri.toString());
                        } else if ("http".equals(scheme) || "https".equals(scheme) || "mailto".equals(scheme) || "tel".equals(scheme)) {
                            openExternally(uri);
                        }
                    }
                    childView.destroy();
                    return true;
                }
            });
            WebView.WebViewTransport transport = (WebView.WebViewTransport) resultMsg.obj;
            transport.setWebView(transportView);
            resultMsg.sendToTarget();
            return true;
        }

        @Override
        public boolean onShowFileChooser(
                WebView webView,
                ValueCallback<Uri[]> filePathCallback,
                FileChooserParams fileChooserParams
        ) {
            if (pendingFileCallback != null) {
                filePathCallback.onReceiveValue(null);
                return true;
            }
            pendingFileCallback = filePathCallback;

            Intent intent = new Intent(Intent.ACTION_GET_CONTENT);
            intent.addCategory(Intent.CATEGORY_OPENABLE);
            intent.setType("*/*");
            if (fileChooserParams.getMode() == FileChooserParams.MODE_OPEN_MULTIPLE) {
                intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
            }

            String[] mimes = normalizeAcceptTypes(fileChooserParams.getAcceptTypes());
            if (mimes.length == 1) {
                intent.setType(mimes[0]);
            } else if (mimes.length > 1) {
                intent.putExtra(Intent.EXTRA_MIME_TYPES, mimes);
            }

            try {
                fileChooserLauncher.launch(Intent.createChooser(intent, "选择文件"));
                return true;
            } catch (Exception e) {
                pendingFileCallback = null;
                return false;
            }
        }

        private String[] normalizeAcceptTypes(@Nullable String[] raw) {
            if (raw == null || raw.length == 0) return new String[0];
            Set<String> out = new LinkedHashSet<>();
            for (String item : raw) {
                if (item == null) continue;
                for (String token : item.split(",")) {
                    String t = token.trim();
                    if (t.isEmpty() || "*/*".equals(t)) {
                        return new String[0];
                    }
                    if (t.contains("/")) {
                        out.add(t);
                    } else if (t.startsWith(".")) {
                        String mime = MimeTypeMap.getSingleton().getMimeTypeFromExtension(t.substring(1).toLowerCase());
                        if (mime != null) out.add(mime);
                    }
                }
            }
            return out.toArray(new String[0]);
        }

        @Override
        public void onPermissionRequestCanceled(PermissionRequest request) {
            if (pendingWebPermission == request) pendingWebPermission = null;
        }

        @Override
        public void onPermissionRequest(PermissionRequest request) {
            Uri origin = request.getOrigin();
            if (pendingWebPermission != null || !isServerOrigin(origin.toString())) {
                request.deny();
                return;
            }
            List<String> needed = new ArrayList<>();
            List<String> alreadyGranted = new ArrayList<>();
            for (String res : request.getResources()) {
                if (PermissionRequest.RESOURCE_AUDIO_CAPTURE.equals(res)) {
                    if (ContextCompat.checkSelfPermission(WebHostActivity.this, Manifest.permission.RECORD_AUDIO)
                            == PackageManager.PERMISSION_GRANTED) {
                        alreadyGranted.add(res);
                    } else {
                        needed.add(Manifest.permission.RECORD_AUDIO);
                    }
                } else if (PermissionRequest.RESOURCE_VIDEO_CAPTURE.equals(res)) {
                    if (ContextCompat.checkSelfPermission(WebHostActivity.this, Manifest.permission.CAMERA)
                            == PackageManager.PERMISSION_GRANTED) {
                        alreadyGranted.add(res);
                    } else {
                        needed.add(Manifest.permission.CAMERA);
                    }
                }
            }
            if (needed.isEmpty()) {
                if (!alreadyGranted.isEmpty()) {
                    request.grant(alreadyGranted.toArray(new String[0]));
                } else {
                    request.deny();
                }
            } else {
                pendingWebPermission = request;
                runtimePermissionLauncher.launch(needed.toArray(new String[0]));
            }
        }

        @Override
        public boolean onJsAlert(WebView view, String url, String message, JsResult result) {
            new MaterialAlertDialogBuilder(WebHostActivity.this)
                    .setTitle(R.string.app_name)
                    .setMessage(message)
                    .setPositiveButton("好", (d, w) -> result.confirm())
                    .setOnCancelListener(d -> result.cancel())
                    .show();
            return true;
        }

        @Override
        public boolean onJsConfirm(WebView view, String url, String message, JsResult result) {
            new MaterialAlertDialogBuilder(WebHostActivity.this)
                    .setTitle("确认操作")
                    .setMessage(message)
                    .setPositiveButton("确定", (d, w) -> result.confirm())
                    .setNegativeButton("取消", (d, w) -> result.cancel())
                    .setOnCancelListener(d -> result.cancel())
                    .show();
            return true;
        }

        @Override
        public boolean onJsPrompt(WebView view, String url, String message, String defaultValue, JsPromptResult result) {
            EditText input = new EditText(WebHostActivity.this);
            input.setText(defaultValue);
            new MaterialAlertDialogBuilder(WebHostActivity.this)
                    .setTitle(message)
                    .setView(input)
                    .setPositiveButton("确定", (d, w) -> result.confirm(input.getText().toString()))
                    .setNegativeButton("取消", (d, w) -> result.cancel())
                    .setOnCancelListener(d -> result.cancel())
                    .show();
            return true;
        }
    }
}
