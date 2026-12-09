#!/usr/bin/env bash
# syso 以 binutils 的 windres 生成 Windows 桌面版的 COFF 资源文件：图标、清单与版本信息
# 用法：build/windows/syso.sh <版本号（如 0.2.0 或 0.0.0）> <输出 .syso 路径>；windres 取环境变量 WINDRES，默认 x86_64-w64-mingw32-windres，以系统的 cpp 预处理
set -euo pipefail
ver=$1
output=$2
core="${ver%%-*}"
IFS='.' read -r v1 v2 v3 v4 _ <<< "${core}.0.0.0"
v1=${v1:-0}; v2=${v2:-0}; v3=${v3:-0}; v4=${v4:-0}
root=$(cd "$(dirname "$0")/../.." && pwd)

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

sed "s/version=\"0\.0\.0\"/version=\"${v1}.${v2}.${v3}.${v4}\"/" "$root/build/windows/wails.exe.manifest" > "$work/app.manifest"
cp "$root/build/windows/icon.ico" "$work/icon.ico"
cat > "$work/app.rc" <<EOF
LANGUAGE 0, 0
3 ICON "icon.ico"
1 24 "app.manifest"
1 VERSIONINFO
FILEVERSION ${v1},${v2},${v3},${v4}
PRODUCTVERSION ${v1},${v2},${v3},${v4}
FILEFLAGSMASK 0x3fL
FILEFLAGS 0x0L
FILEOS 0x40004L
FILETYPE 0x1L
FILESUBTYPE 0x0L
BEGIN
  BLOCK "StringFileInfo"
  BEGIN
    BLOCK "000004b0"
    BEGIN
      VALUE "Comments", "Antigravity2API\0"
      VALUE "CompanyName", "Mag1cFall\0"
      VALUE "FileDescription", "Google Antigravity API proxy\0"
      VALUE "FileVersion", "${core}\0"
      VALUE "LegalCopyright", "Copyright (c) 2026 Mag1cFall\0"
      VALUE "ProductName", "Antigravity2API\0"
      VALUE "ProductVersion", "${core}\0"
    END
  END
  BLOCK "VarFileInfo"
  BEGIN
    VALUE "Translation", 0x0000, 1200
  END
END
EOF

(cd "$work" && "${WINDRES:-x86_64-w64-mingw32-windres}" --preprocessor=cpp -O coff -F pe-x86-64 app.rc -o app.syso)
mv "$work/app.syso" "$output"
