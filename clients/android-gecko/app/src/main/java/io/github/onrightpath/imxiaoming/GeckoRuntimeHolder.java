package io.github.onrightpath.imxiaoming;

import android.content.Context;

import androidx.annotation.NonNull;
import androidx.annotation.Nullable;

import org.mozilla.geckoview.GeckoResult;
import org.mozilla.geckoview.GeckoRuntime;
import org.mozilla.geckoview.GeckoRuntimeSettings;
import org.mozilla.geckoview.GeckoSession;
import org.mozilla.geckoview.WebExtension;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;

public final class GeckoRuntimeHolder {
    private static final String BRIDGE_URI = "resource://android/assets/imx-bridge/";
    private static final String BRIDGE_ID = "imx-bridge@onrightpath.github.io";

    private static GeckoRuntime runtime;
    private static GeckoResult<WebExtension> bridgeExtensionFuture;
    private static final Map<String, GeckoSession> pendingSessions = new ConcurrentHashMap<>();

    private GeckoRuntimeHolder() {}

    @NonNull
    public static synchronized GeckoRuntime getRuntime(@NonNull Context context) {
        if (runtime != null) return runtime;

        Context appCtx = context.getApplicationContext();
        File configFile = writeGeckoPrefsYaml(appCtx);

        GeckoRuntimeSettings.Builder builder = new GeckoRuntimeSettings.Builder()
                .consoleOutput(false)
                .automaticFontSizeAdjustment(false)
                .preferredColorScheme(
                        "dark".equals(AppConfig.getLastTheme(appCtx))
                                ? GeckoRuntimeSettings.COLOR_SCHEME_DARK
                                : GeckoRuntimeSettings.COLOR_SCHEME_LIGHT
                );

        if (configFile != null) {
            builder.configFilePath(configFile.getAbsolutePath());
        }

        runtime = GeckoRuntime.create(appCtx, builder.build());
        bridgeExtensionFuture = runtime.getWebExtensionController().ensureBuiltIn(BRIDGE_URI, BRIDGE_ID);
        return runtime;
    }

    @NonNull
    public static synchronized GeckoResult<WebExtension> getBridgeExtension(@NonNull Context context) {
        getRuntime(context);
        if (bridgeExtensionFuture == null) {
            bridgeExtensionFuture = runtime.getWebExtensionController().ensureBuiltIn(BRIDGE_URI, BRIDGE_ID);
        }
        return bridgeExtensionFuture;
    }

    @Nullable
    public static File writeGeckoPrefsYaml(@NonNull Context context) {
        boolean forceTls12 = AppConfig.isForceTls12(context);
        int tlsMax = forceTls12 ? 3 : 4;
        String yaml = "prefs:\n"
                + "  security.tls.enable_kyber: false\n"
                + "  network.http.http3.enable: false\n"
                + "  network.http.http3.enabled: false\n"
                + "  network.http.http3.enable_kyber: false\n"
                + "  security.tls.enable_0rtt_data: false\n"
                + "  security.tls.version.min: 3\n"
                + "  security.tls.version.max: " + tlsMax + "\n"
                + "  apz.allow_zooming: false\n";

        File file = new File(context.getFilesDir(), "geckoview-prefs.yaml");
        try (FileOutputStream fos = new FileOutputStream(file)) {
            fos.write(yaml.getBytes(StandardCharsets.UTF_8));
            return file;
        } catch (IOException e) {
            return null;
        }
    }

    @NonNull
    public static String stashPendingSession(@NonNull GeckoSession session) {
        String id = UUID.randomUUID().toString();
        pendingSessions.put(id, session);
        return id;
    }

    @Nullable
    public static GeckoSession takePendingSession(@Nullable String id) {
        if (id == null) return null;
        return pendingSessions.remove(id);
    }
}
