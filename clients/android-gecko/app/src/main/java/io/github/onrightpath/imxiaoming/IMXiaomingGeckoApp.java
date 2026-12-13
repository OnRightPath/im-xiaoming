package io.github.onrightpath.imxiaoming;

import android.app.Application;

public final class IMXiaomingGeckoApp extends Application {
    @Override
    public void onCreate() {
        super.onCreate();
        GeckoRuntimeHolder.getRuntime(this);
    }
}
