%global debug_package %{nil}
%{!?raw_version:%global raw_version 1.5.1}
%{!?rpm_version:%global rpm_version 1.5.1}
%{!?rpm_release:%global rpm_release 1}

Name:           sora-ime-ja
Version:        %{rpm_version}
Release:        %{rpm_release}
Summary:        Sora Japanese dictionary data (public azooKey snapshot)
License:        Apache-2.0 AND LicenseRef-MITNC-1.0
URL:            https://github.com/kasuganosora/ime
Source0:        %{name}-%{raw_version}.tar.gz
BuildArch:      noarch

Requires:       sora-ime = %{rpm_version}-%{rpm_release}
Requires(post): coreutils
Requires(postun): coreutils

%description
Japanese dictionary data for the Sora 日本語 Fcitx5 and IBus input sources.
It contains the compiled public azooKey snapshot (Apache-2.0), its upstream
license, and the data manifest. Install sora-ime for the input engines and the
preferences application. Versions are kept under /usr/share/imecore/ja/versions
and activated atomically through /usr/share/imecore/ja/current.

%prep
%setup -q -n %{name}-%{raw_version}

%build
# The data pack is compiled before source packaging.

%install
ja_version="%{rpm_version}-%{rpm_release}"
ja_dir="imecore/ja/versions/${ja_version}"
install -d "%{buildroot}%{_datadir}/imecore/ja/versions/${ja_version}"
install -m 0644 \
  "${ja_dir}/manifest.json" \
  "${ja_dir}/system.jadict" \
  "${ja_dir}/conn.bin" \
  "${ja_dir}/LICENSE.azookey.txt" \
  "${ja_dir}/SHA256SUMS" \
  "%{buildroot}%{_datadir}/imecore/ja/versions/${ja_version}/"
install -d %{buildroot}%{_datadir}/doc/%{name}
install -m 0644 docs/NOTICE %{buildroot}%{_datadir}/doc/%{name}/NOTICE

%post
ja_root="%{_datadir}/imecore/ja"
ja_version="%{rpm_version}-%{rpm_release}"
ja_dir="$ja_root/versions/$ja_version"
if [ ! -f "$ja_dir/manifest.json" ]; then
    echo "sora-ime-ja: missing $ja_dir/manifest.json" >&2
    exit 1
fi
if ! (cd "$ja_dir" && sha256sum -c SHA256SUMS >/dev/null); then
    echo "sora-ime-ja: pack checksum verification failed in $ja_dir" >&2
    exit 1
fi
ja_tmp="$ja_root/.current.$$"
rm -f "$ja_tmp"
if ! ln -s "versions/$ja_version" "$ja_tmp"; then
    exit 1
fi
if ! mv -Tf "$ja_tmp" "$ja_root/current"; then
    rm -f "$ja_tmp"
    exit 1
fi

%postun
if [ "$1" -eq 0 ]; then
    ja_root="%{_datadir}/imecore/ja"
    ja_version="%{rpm_version}-%{rpm_release}"
    if [ -L "$ja_root/current" ]; then
        ja_target="$(readlink "$ja_root/current" 2>/dev/null || :)"
        if [ "$ja_target" = "versions/$ja_version" ]; then
            rm -f "$ja_root/current"
        else
            case "$ja_target" in
                versions/*)
                    if [ ! -e "$ja_root/current" ]; then
                        rm -f "$ja_root/current"
                    fi
                    ;;
            esac
        fi
    fi
    rmdir "$ja_root/versions/$ja_version" 2>/dev/null || :
    rmdir "$ja_root/versions" 2>/dev/null || :
    rmdir "$ja_root" 2>/dev/null || :
fi

%files
%dir %{_datadir}/imecore/ja
%dir %{_datadir}/imecore/ja/versions
%dir %{_datadir}/imecore/ja/versions/%{rpm_version}-%{rpm_release}
%dir %{_datadir}/doc/%{name}
%{_datadir}/imecore/ja/versions/%{rpm_version}-%{rpm_release}/manifest.json
%{_datadir}/imecore/ja/versions/%{rpm_version}-%{rpm_release}/system.jadict
%{_datadir}/imecore/ja/versions/%{rpm_version}-%{rpm_release}/conn.bin
%{_datadir}/imecore/ja/versions/%{rpm_version}-%{rpm_release}/SHA256SUMS
%license %{_datadir}/imecore/ja/versions/%{rpm_version}-%{rpm_release}/LICENSE.azookey.txt
%doc %{_datadir}/doc/%{name}/NOTICE

%changelog
* Thu Dec 31 2026 Sora Contributors <https://github.com/kasuganosora/ime> - 1.5.1-1
- Align versioned Japanese dictionary data package with sora-ime 1.5.1

* Thu Dec 31 2026 Sora Contributors <https://github.com/kasuganosora/ime> - 1.5.0-1
- Add the optional public azooKey Japanese dictionary data package for the
  Sora Japanese Fcitx5 and IBus input sources, with versioned data directories
  and atomic activation through /usr/share/imecore/ja/current
