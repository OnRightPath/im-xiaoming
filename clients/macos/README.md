# im 小明 macOS 客户端

基于原生 Swift、AppKit 与 WKWebView 构建的轻量 macOS 客户端，默认连接本地服务 `http://127.0.0.1:20204`，可在设置中切换为任意自建 `im 小明` 服务器地址。

## 编译与安装

在 macOS（macOS 13.0+）上执行：

```bash
chmod +x build.sh
./build.sh --install
```

产物将安装到 `/Applications/im 小明.app`。附加 `--dmg` 可同时在 `dist/` 目录生成 `.dmg` 安装包。

## 常用快捷键

- `⌘,` 打开连接设置，切换预设入口或自定义服务器地址
- `⌘N` 新建独立窗口
- `⌘R` 重新加载，`⇧⌘R` 强制刷新
- `⌘=` / `⌘-` / `⌘0` 调整页面缩放
- `⌘K` 打开工作台全局搜索
