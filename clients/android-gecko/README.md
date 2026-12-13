# im 小明 Android 客户端 · GeckoView 独立内核版

基于 **Mozilla GeckoView 136**（MPL-2.0）独立渲染与 NSS 网络内核构建，不依赖 Android 系统 WebView，适合需要独立 TLS/网络栈配置的移动网络环境。

## 核心特性

- **独立 Firefox 136 / NSS 内核**：通过 `geckoview-prefs.yaml` 控制 TLS 选项（如关闭 Kyber 抗量子大包与 HTTP/3，提升弱网与特殊运营商链路下的握手稳定性）。
- **全功能原生体验**：内置 `imx-bridge` 扩展实现 Edge-to-Edge 沉浸状态栏、键盘避让、明暗主题同步、系统返回手势闭环与顶部状态栏长按切服。
- **原生子窗与文件传输**：`window.open` 在独立子窗承接同源全屏文件与白板讲解，文件下载直接保存至系统下载目录。

## 编译

需预先配置 JDK 17 与 Android SDK（通过 `JAVA_HOME` / `ANDROID_HOME` 指定）；正式签名建议设置环境变量 `IMX_KEYSTORE_FILE`、`IMX_KEYSTORE_PASS`、`IMX_KEY_ALIAS`、`IMX_KEY_PASS`。

```bash
chmod +x build.sh
./build.sh
```

构建产物位于 `dist/im-xiaoming-gecko-v2.0.0-arm64.apk`。
