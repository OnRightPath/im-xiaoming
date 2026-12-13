package io.github.onrightpath.imxiaoming;

import android.os.Bundle;
import android.text.TextUtils;

import androidx.activity.OnBackPressedCallback;
import androidx.annotation.NonNull;
import androidx.annotation.Nullable;

public final class ChildWebActivity extends WebHostActivity {
    public static final String EXTRA_URL = "extra_url";

    @Override
    protected void onCreate(@Nullable Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);

        getOnBackPressedDispatcher().addCallback(this, new OnBackPressedCallback(true) {
            @Override
            public void handleOnBackPressed() {
                if (webView.canGoBack()) {
                    webView.goBack();
                } else {
                    finish();
                }
            }
        });
    }

    @NonNull
    @Override
    protected String resolveInitialUrl() {
        String url = getIntent() != null ? getIntent().getStringExtra(EXTRA_URL) : null;
        return !TextUtils.isEmpty(url) ? url : AppConfig.getServerUrl(this);
    }
}
