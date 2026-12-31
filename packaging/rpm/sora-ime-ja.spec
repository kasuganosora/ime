%global debug_package %{nil}
%{!?raw_version:%global raw_version 1.5.0}
%{!?rpm_version:%global rpm_version 1.5.0}
%{!?rpm_release:%global rpm_release 1}

Name:           sora-ime-ja
Version:        %{rpm_version}
Release:        %{rpm_release}
Summary:        Sora Japanese dictionary data (public azooKey snapshot)
License:        Apache-2.0 AND GPL-3.0-or-later
URL:            https://github.com/kasuganosora/ime
Source0:        %{name}-%{raw_version}.tar.gz
BuildArch:      noarch

Requires:       sora-ime = %{rpm_version}-%{rpm_release}

%description
Japanese dictionary data for the Sora 日本語 Fcitx5 and IBus input sources.
It contains the compiled public azooKey snapshot (Apache-2.0), its upstream
license, and the data manifest. Install sora-ime for the input engines and the
preferences application.

%prep
%setup -q -n %{name}-%{raw_version}

%build
# The data pack is compiled before source packaging.

%install
install -d %{buildroot}%{_datadir}/imecore/ja
install -m 0644 \
  imecore/ja/manifest.json \
  imecore/ja/system.jadict \
  imecore/ja/conn.bin \
  imecore/ja/LICENSE.azookey.txt \
  %{buildroot}%{_datadir}/imecore/ja/
install -d %{buildroot}%{_datadir}/doc/%{name}
install -m 0644 docs/NOTICE %{buildroot}%{_datadir}/doc/%{name}/NOTICE

%files
%dir %{_datadir}/imecore/ja
%dir %{_datadir}/doc/%{name}
%{_datadir}/imecore/ja/manifest.json
%{_datadir}/imecore/ja/system.jadict
%{_datadir}/imecore/ja/conn.bin
%license %{_datadir}/imecore/ja/LICENSE.azookey.txt
%doc %{_datadir}/doc/%{name}/NOTICE

%changelog
* Thu Dec 31 2026 Sora Contributors <https://github.com/kasuganosora/ime> - 1.5.0-1
- Add the optional public azooKey Japanese dictionary data package for the
  Sora Japanese Fcitx5 and IBus input sources
