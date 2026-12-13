package io.github.onrightpath.imxiaoming;

import android.os.Bundle;
import android.text.TextUtils;

import androidx.activity.OnBackPressedCallback;
import androidx.annotation.NonNull;
import androidx.annotation.Nullable;

import org.mozilla.geckoview.GeckoSession;

public final class ChildGeckoActivity extends GeckoHostActivity {
    public static final String EXTRA_SESSION_TOKEN = "extra_session_token";
    public static final String EXTRA_URL = "extra_url";

    @Override
    protected void onCreate(@Nullable Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);

        getOnBackPressedDispatcher().addCallback(this, new OnBackPressedCallback(true) {
            @Override
            public void handleOnBackPressed() {
                if (canGoBack && session != null) {
                    session.goBack();
                } else {
                    finish();
                }
            }
        });
    }

    @Nullable
    @Override
    protected GeckoSession takePrecreatedSession() {
        String token = getIntent() != null ? getIntent().getStringExtra(EXTRA_SESSION_TOKEN) : null;
        return GeckoRuntimeHolder.takePendingSession(token);
    }

    @NonNull
    @Override
    protected String resolveInitialUrl() {
        String url = getIntent() != null ? getIntent().getStringExtra(EXTRA_URL) : null;
        return !TextUtils.isEmpty(url) ? url : AppConfig.getServerUrl(this);
    }
}
