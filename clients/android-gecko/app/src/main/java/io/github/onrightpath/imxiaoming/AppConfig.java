package io.github.onrightpath.imxiaoming;

import android.content.Context;
import android.content.SharedPreferences;
import android.net.Uri;

import androidx.annotation.NonNull;
import androidx.annotation.Nullable;

public final class AppConfig {
    public static final String DEFAULT_SERVER_URL = "https://im-xiaoming.example.com";
    private static final String PREFS_NAME = "im_xiaoming_gecko_prefs";
    private static final String KEY_SERVER_URL = "server_url";
    private static final String KEY_LAST_THEME = "last_theme";
    private static final String KEY_FORCE_TLS12 = "force_tls12";

    public static final class Preset {
        public final String name;
        public final String url;
        public final String note;

        public Preset(String name, String url, String note) {
            this.name = name;
            this.url = url;
            this.note = note;
        }
    }

    public static final Preset[] PRESETS = new Preset[]{
            new Preset("自建公网", "https://im-xiaoming.example.com", "替换为你的 HTTPS 服务端域名"),
            new Preset("本机调试", "http://127.0.0.1:20204", "配合 adb reverse tcp:20204 tcp:20204 使用"),
    };

    private AppConfig() {}

    private static SharedPreferences prefs(@NonNull Context context) {
        return context.getApplicationContext().getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
    }

    @NonNull
    public static String getServerUrl(@NonNull Context context) {
        String stored = prefs(context).getString(KEY_SERVER_URL, null);
        String normalized = normalizeUrl(stored);
        return normalized != null ? normalized : DEFAULT_SERVER_URL;
    }

    public static boolean setServerUrl(@NonNull Context context, @Nullable String raw) {
        String normalized = normalizeUrl(raw);
        if (normalized == null) return false;
        prefs(context).edit().putString(KEY_SERVER_URL, normalized).apply();
        return true;
    }

    @Nullable
    public static String getServerHost(@NonNull Context context) {
        Uri uri = Uri.parse(getServerUrl(context));
        String host = uri.getHost();
        return host != null ? host.toLowerCase() : null;
    }

    @NonNull
    public static String getLastTheme(@NonNull Context context) {
        String theme = prefs(context).getString(KEY_LAST_THEME, "light");
        return "dark".equals(theme) ? "dark" : "light";
    }

    public static void setLastTheme(@NonNull Context context, @Nullable String theme) {
        prefs(context).edit().putString(KEY_LAST_THEME, "dark".equals(theme) ? "dark" : "light").apply();
    }

    public static boolean isForceTls12(@NonNull Context context) {
        return prefs(context).getBoolean(KEY_FORCE_TLS12, false);
    }

    public static void setForceTls12(@NonNull Context context, boolean value) {
        prefs(context).edit().putBoolean(KEY_FORCE_TLS12, value).apply();
    }

    @Nullable
    public static String normalizeUrl(@Nullable String raw) {
        if (raw == null) return null;
        String text = raw.trim();
        if (text.isEmpty()) return null;
        if (!text.contains("://")) {
            text = "https://" + text;
        }
        Uri uri = Uri.parse(text);
        String scheme = uri.getScheme();
        String host = uri.getHost();
        if (scheme == null || host == null || host.isEmpty()) return null;
        String lowerScheme = scheme.toLowerCase();
        if (!"https".equals(lowerScheme) && !"http".equals(lowerScheme)) return null;

        String result = uri.buildUpon().scheme(lowerScheme).build().toString();
        if (result.endsWith("/") && uri.getPath() != null && "/".equals(uri.getPath())
                && uri.getQuery() == null && uri.getFragment() == null) {
            result = result.substring(0, result.length() - 1);
        }
        return result;
    }
}
