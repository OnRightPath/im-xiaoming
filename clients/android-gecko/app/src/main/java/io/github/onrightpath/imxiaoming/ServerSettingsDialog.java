package io.github.onrightpath.imxiaoming;

import android.content.Context;
import android.text.InputType;
import android.util.TypedValue;
import android.view.ViewGroup;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.widget.Toast;

import androidx.annotation.NonNull;
import androidx.appcompat.app.AlertDialog;

import com.google.android.material.chip.Chip;
import com.google.android.material.chip.ChipGroup;
import com.google.android.material.dialog.MaterialAlertDialogBuilder;
import com.google.android.material.materialswitch.MaterialSwitch;
import com.google.android.material.textfield.TextInputEditText;
import com.google.android.material.textfield.TextInputLayout;

public final class ServerSettingsDialog {
    public interface OnServerSavedListener {
        void onServerSaved(@NonNull String url);
    }

    private ServerSettingsDialog() {}

    public static void show(@NonNull Context context, @NonNull OnServerSavedListener listener) {
        int padH = dp(context, 22);
        int padTop = dp(context, 12);
        int padBottom = dp(context, 6);

        LinearLayout root = new LinearLayout(context);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setPadding(padH, padTop, padH, padBottom);

        ChipGroup chipGroup = new ChipGroup(context);
        chipGroup.setSingleSelection(true);
        chipGroup.setSelectionRequired(false);

        TextInputLayout inputLayout = new TextInputLayout(context);
        inputLayout.setHint("远程服务器地址");
        LinearLayout.LayoutParams inputParams = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT
        );
        inputParams.topMargin = dp(context, 12);
        inputLayout.setLayoutParams(inputParams);

        TextInputEditText editText = new TextInputEditText(context);
        editText.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        editText.setSingleLine(true);
        String currentUrl = AppConfig.getServerUrl(context);
        editText.setText(currentUrl);
        editText.setSelection(currentUrl.length());
        inputLayout.addView(editText);

        for (AppConfig.Preset preset : AppConfig.PRESETS) {
            Chip chip = new Chip(context);
            chip.setText(preset.name);
            chip.setCheckable(true);
            chip.setChecked(preset.url.equals(currentUrl));
            chip.setOnClickListener(v -> {
                editText.setText(preset.url);
                editText.setSelection(preset.url.length());
                inputLayout.setError(null);
            });
            chipGroup.addView(chip);
        }

        boolean initialTls12 = AppConfig.isForceTls12(context);
        MaterialSwitch tls12Switch = new MaterialSwitch(context);
        tls12Switch.setText("强制经典 TLS 1.2 握手");
        tls12Switch.setChecked(initialTls12);
        LinearLayout.LayoutParams swParams = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT
        );
        swParams.topMargin = dp(context, 12);
        tls12Switch.setLayoutParams(swParams);

        TextView status = new TextView(context);
        status.setText("Gecko 136 独立内核 · 已关闭抗量子 Kyber 大包与 HTTP/3 · 切换 TLS 版本需重启生效");
        status.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12);
        status.setAlpha(0.75f);
        LinearLayout.LayoutParams statusParams = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT
        );
        statusParams.topMargin = dp(context, 8);
        status.setLayoutParams(statusParams);

        root.addView(chipGroup);
        root.addView(inputLayout);
        root.addView(tls12Switch);
        root.addView(status);

        AlertDialog dialog = new MaterialAlertDialogBuilder(context)
                .setTitle("连接设置")
                .setView(root)
                .setNegativeButton("取消", null)
                .setPositiveButton("保存并连接", null)
                .create();

        dialog.setOnShowListener(d -> dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(v -> {
            String raw = editText.getText() != null ? editText.getText().toString() : "";
            String normalized = AppConfig.normalizeUrl(raw);
            if (normalized == null) {
                inputLayout.setError("请输入有效的 http 或 https 地址");
                return;
            }
            boolean nextTls12 = tls12Switch.isChecked();
            AppConfig.setServerUrl(context, normalized);
            AppConfig.setForceTls12(context, nextTls12);
            GeckoRuntimeHolder.writeGeckoPrefsYaml(context);

            dialog.dismiss();
            if (nextTls12 != initialTls12) {
                Toast.makeText(context, "TLS 版本已保存，彻底关闭重开应用后生效", Toast.LENGTH_LONG).show();
            }
            listener.onServerSaved(normalized);
        }));

        dialog.show();
    }

    private static int dp(@NonNull Context context, int value) {
        return Math.round(TypedValue.applyDimension(
                TypedValue.COMPLEX_UNIT_DIP,
                value,
                context.getResources().getDisplayMetrics()
        ));
    }
}
