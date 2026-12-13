package io.github.onrightpath.imxiaoming;

import android.content.Intent;
import android.os.Bundle;
import android.os.SystemClock;
import android.view.View;
import android.widget.Toast;

import androidx.activity.OnBackPressedCallback;
import androidx.annotation.NonNull;
import androidx.annotation.Nullable;

public final class MainActivity extends GeckoHostActivity {
    public static final String ACTION_SERVER_SETTINGS = "io.github.onrightpath.imxiaoming.ACTION_SERVER_SETTINGS";

    private long lastBackPressMs = 0L;

    @Override
    protected void onCreate(@Nullable Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);

        getOnBackPressedDispatcher().addCallback(this, new OnBackPressedCallback(true) {
            @Override
            public void handleOnBackPressed() {
                if (errorOverlay.getVisibility() == View.VISIBLE) {
                    confirmExit();
                    return;
                }
                tryCloseOverlayThen(() -> {
                    if (canGoBack && session != null) {
                        session.goBack();
                    } else {
                        confirmExit();
                    }
                });
            }
        });

        handleShortcutIntent(getIntent());
    }

    @Override
    protected void onNewIntent(@NonNull Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        handleShortcutIntent(intent);
    }

    private void handleShortcutIntent(@Nullable Intent intent) {
        if (intent != null && ACTION_SERVER_SETTINGS.equals(intent.getAction())) {
            rootContainer.post(this::showServerSettings);
        }
    }

    private void confirmExit() {
        long now = SystemClock.uptimeMillis();
        if (now - lastBackPressMs < 2000L) {
            finish();
        } else {
            lastBackPressMs = now;
            Toast.makeText(this, R.string.back_exit_hint, Toast.LENGTH_SHORT).show();
        }
    }

    @NonNull
    @Override
    protected String resolveInitialUrl() {
        return AppConfig.getServerUrl(this);
    }
}
