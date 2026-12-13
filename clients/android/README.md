# im 小明 Android 客户端（WebView 版）

原生 Android 轻量沉浸客户端，支持通过桌面快捷方式或顶部状态栏长按切换自建 `im 小明` 服务器地址。

## 编译

需预先配置 JDK 17 与 Android SDK（通过 `JAVA_HOME` / `ANDROID_HOME` 指定）；正式签名建议设置环境变量 `IMX_KEYSTORE_FILE`、`IMX_KEYSTORE_PASS`、`IMX_KEY_ALIAS`、`IMX_KEY_PASS`。

```bash
chmod +x build.sh
./build.sh
```

构建产物位于 `dist/im-xiaoming-v2.1.0.apk`。本地调试时可配合 `adb reverse tcp:20204 tcp:20204` 直连开发机服务。
