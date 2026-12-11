# easy-unlocker — 品牌标志

## 当前图标：指纹手机（2026-12-11 定稿）

电脑前一台手机，手机屏幕上一个指纹：手机上按一下，电脑这边解开。负责人从设计师用 Gemini 网页（Nano Banana）出的 4 个变体里选的变体 1。负责人明确要保留 3D 质感，**不要改画成矢量**，各尺寸都从 Gemini 原图缩放得到。

| 文件 | 用途 |
|---|---|
| `easy-unlocker-icon.png` | 主图标，1024 px，透明底，3D。README 用它；各平台 64 px 以上的位图都从它缩放 |
| `easy-unlocker-icon-flat.png` | 扁平版，512 px，Gemini 按主图出的简化图。托盘和 32 px 以下的应用图标用它 |
| `easy-unlocker-logo.png` / `-dark.png` | 横版字标 1600×410，浅底（透明）/ 深底，给 OG、社交预览这类不吃 SVG 的场合 |

Gemini 原图（2048 px，白底和透明底各一份）不进仓库，放在交接目录 `eu-ui-1211/icons-gemini-v2/原图/`。

## 各平台怎么来的

生成脚本不进仓库（`build.py`，交接目录 `eu-ui-1211/icons-final/`），规则：

- **Windows 应用图标** `desktop/resources/app.ico`：16、20、24 用扁平版；32、40、48、64、128、256 用 3D 原图缩放，64 以下轻度锐化。48 及以下存 32 位位图，64 起存 PNG。改完用 `rsrc` 重生成 `desktop/rsrc_windows_{amd64,arm64}.syso`。
- **托盘** `desktop/resources/tray.ico`：16 到 64 七档全用扁平版。缩小后把白色图形的覆盖率拉陡，细线不发灰；32 及以下手机画成实白，不画指纹，因为指纹线这时细到半个像素，只会变成噪点。
- **Android**：
  - 自适应图标前景是 3D 原图，本体占 108dp 画布里的 74dp，按各密度存 PNG（`drawable-*dpi/ic_launcher_foreground.png`）。
  - 背景是同色上浅下深渐变（`drawable/ic_launcher_background.xml`）。
  - API 33 单色层取扁平版的白色图形（`drawable-*dpi/ic_launcher_monochrome.png`）。
  - 旧式 `mipmap-*dpi/ic_launcher.png` 也换成 3D 版，留作兜底。
  - 通知小图标 `ic_unlocker` 是功能图标，没动。
- **iOS** `AppIcon.png`：1024 不透明满版，3D 本体放大 4% 裁掉外沿斜面，四角垫同色渐变，系统再切圆角。

## 体积纪律

只放上表这几张。不要提交同一图形的多尺寸副本和打包 zip；要别的尺寸时从 `easy-unlocker-icon.png` 现场缩放。

## 旧标志（青色开锁「Agent 脸」）

2026-12-11 整体换掉。旧的 SVG、PNG、定稿原图和预览图都从这个目录删了，需要时到 git 历史里取。
