#!/bin/bash
# Copyright 2026 ALTESSA SOLUTIONS INC.
# Use of this source code is governed by the MIT license in the LICENSE file.
# Install the release variant only in the disposable Windows packaging runner.
set -euo pipefail
package="$MINGW_PACKAGE_PREFIX-libtiff"
scripts=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
archive=$(bash "$scripts/msys2-source.sh" "$package" "$work")
tar -xf "$archive"
cd mingw-w64-libtiff
grep -q -- '--enable-jbig' PKGBUILD
sed -i 's/--enable-jbig/--disable-jbig/g' PKGBUILD
# makepkg --syncdeps installs build dependencies through sudo, which MSYS2
# lacks; the runner's shell may install them with pacman directly.
# A PKGBUILD may read CARCH, which makepkg sets and this shell does not: unset,
# it silently drops what it guards (libtiff 4.7.2-2 guards python-sphinx with
# it), and makepkg then refuses the dependency nobody installed.
CARCH=${MSYSTEM_CARCH:-${MINGW_PACKAGE_PREFIX##*-}}
export CARCH
# shellcheck disable=SC1091,SC2154
deps=$(source ./PKGBUILD && printf '%s\n' "${depends[@]:-}" "${makedepends[@]:-}" "${checkdepends[@]:-}")
mapfile -t deps < <(grep -v '^$' <<< "$deps")
pacman -S --needed --noconfirm "${deps[@]}"
MAKEFLAGS="-j$(nproc)" PKGDEST="$PWD" makepkg-mingw --noconfirm
read -r _ version < <(pacman -Q "$package")
pacman -U --noconfirm "$PWD/$package-${version#*:}-"*.pkg.tar.zst
