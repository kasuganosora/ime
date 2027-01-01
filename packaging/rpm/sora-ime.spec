%global debug_package %{nil}
%{!?raw_version:%global raw_version 1.5.1}
%{!?rpm_version:%global rpm_version 1.5.1}
%{!?rpm_release:%global rpm_release 1}

Name:           sora-ime
Version:        %{rpm_version}
Release:        %{rpm_release}
Summary:        Sora Chinese Pinyin and Japanese input method for Fcitx5 and IBus
License:        LicenseRef-MITNC-1.0 AND Apache-2.0 AND MIT AND BSD-2-Clause AND Unicode-3.0
URL:            https://github.com/kasuganosora/ime
Source0:        %{name}-%{raw_version}.tar.gz

BuildRequires:  gcc
BuildRequires:  gcc-c++
BuildRequires:  make
BuildRequires:  cmake
BuildRequires:  pkgconf-pkg-config
BuildRequires:  git-core
BuildRequires:  golang
BuildRequires:  ibus-devel
BuildRequires:  fcitx5-devel
BuildRequires:  extra-cmake-modules
BuildRequires:  desktop-file-utils

Requires:       (ibus or fcitx5)
Requires:       hicolor-icon-theme
%if 0%{?__isa_bits} == 64
Requires:       libX11.so.6()(64bit)
Requires:       libvulkan.so.1()(64bit)
Requires:       libfreetype.so.6()(64bit)
%else
Requires:       libX11.so.6
Requires:       libvulkan.so.1
Requires:       libfreetype.so.6
%endif

Recommends:     (google-noto-sans-cjk-vf-fonts or google-noto-sans-cjk-fonts)
Recommends:     (mesa-vulkan-drivers or libvulkan_lvp)
Recommends:     (xorg-x11-server-Xwayland or xwayland)

%description
Sora is a fast, local Chinese Pinyin input method for Linux supporting
both Fcitx5 and IBus frontends, pre-indexed zero-copy mmap dictionaries,
typo correction, context-aware next-word association, and a graphical
preferences editor (sora-preferences). It also provides the Sora 日本語 input
source; Japanese dictionary data is supplied separately by sora-ime-ja.

%prep
%setup -q -n %{name}-%{raw_version}

%build
export GOTOOLCHAIN="${GOTOOLCHAIN:-auto}"
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
export GOSUMDB="${GOSUMDB:-sum.golang.org}"
make linux \
  PREFIX=%{_prefix} \
  LIBDIR=%{_libdir} \
  LIBEXECDIR=%{_libexecdir} \
  DATADIR=%{_datadir} \
  VERSION=%{raw_version} \
  GO_BUILDFLAGS="-trimpath" \
  GO_EXTRA_LDFLAGS="-s -w"

%install
make install \
  DESTDIR=%{buildroot} \
  PREFIX=%{_prefix} \
  LIBDIR=%{_libdir} \
  LIBEXECDIR=%{_libexecdir} \
  DATADIR=%{_datadir} \
  VERSION=%{raw_version}
desktop-file-validate %{buildroot}%{_datadir}/applications/ibus-setup-sora.desktop

%post
/sbin/ldconfig || :
if command -v ibus >/dev/null 2>&1; then
    ibus write-cache --system >/dev/null 2>&1 || :
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1 && [ -d %{_datadir}/icons/hicolor ]; then
    gtk-update-icon-cache -f -t -q %{_datadir}/icons/hicolor >/dev/null 2>&1 || :
fi
if command -v update-desktop-database >/dev/null 2>&1 && [ -d %{_datadir}/applications ]; then
    update-desktop-database -q %{_datadir}/applications >/dev/null 2>&1 || :
fi

%postun
/sbin/ldconfig || :
if command -v ibus >/dev/null 2>&1; then
    ibus write-cache --system >/dev/null 2>&1 || :
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1 && [ -d %{_datadir}/icons/hicolor ]; then
    gtk-update-icon-cache -f -t -q %{_datadir}/icons/hicolor >/dev/null 2>&1 || :
fi
if command -v update-desktop-database >/dev/null 2>&1 && [ -d %{_datadir}/applications ]; then
    update-desktop-database -q %{_datadir}/applications >/dev/null 2>&1 || :
fi

%files
%{_bindir}/sora-preferences
%{_libdir}/libimecore.so.0.%{raw_version}
%{_libdir}/libimecore.so.0
%{_libdir}/libimecore.so
%{_libdir}/fcitx5/libimecore-fcitx5.so
%{_libexecdir}/ibus-engine-imecore
%{_datadir}/fcitx5/addon/imecore.conf
%{_datadir}/fcitx5/inputmethod/sora.conf
%{_datadir}/fcitx5/inputmethod/sora-ja.conf
%{_datadir}/ibus/component/sora.xml
%{_datadir}/applications/ibus-setup-sora.desktop
%{_datadir}/icons/hicolor/scalable/apps/*.svg
%license LICENSE
%dir %{_datadir}/imecore
%{_datadir}/imecore/imecore_*.bin
%license %{_datadir}/imecore/THIRD_PARTY_NOTICES.md

%changelog
* Thu Dec 31 2026 Sora Contributors <https://github.com/kasuganosora/ime> - 1.5.1-1
- Optimize Japanese lattice decoder, prefix cursor lookups, and memory allocations (~2x speedup, >85% lower allocations), and upgrade unspaced surrounding-text association, BOS-weighted prefix prediction, and cross-clause collocation disambiguation

* Thu Dec 31 2026 Sora Contributors <https://github.com/kasuganosora/ime> - 1.5.0-1
- Add independent Japanese input backend, public azooKey data compiler, v1 Japanese dictionary/connection packs, explicit-language sessions, Japanese page snapshots, C++ wrapper support, Fcitx5 and IBus Sora Japanese sources, and the optional sora-ime-ja data package

* Wed Dec 30 2026 Sora Contributors <https://github.com/kasuganosora/ime> - 1.4.1-1
- Unblock prebuilt Windows and Linux libimecore SDK release publishing from hosted macOS arm64 runner capacity outages

* Wed Dec 30 2026 Sora Contributors <https://github.com/kasuganosora/ime> - 1.4.0-1
- Add Windows zero-copy read-only mmap, sub-200us parallel dict loading, runtime heap optimizations, and prebuilt cross-platform libimecore SDK archives

* Sat Dec 26 2026 Sora Contributors <https://github.com/kasuganosora/ime> - 1.3.0-1
- Add V-mode radical/stroke lookup (imecore_radical.bin) and visual user dictionary editor with live hot-reload

* Fri Dec 25 2026 Sora Contributors <https://github.com/kasuganosora/ime> - 1.2.0-1
- Package Sora Chinese Pinyin IME for Fcitx5 and IBus across Fedora, RHEL, and openSUSE
