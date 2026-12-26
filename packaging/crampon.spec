# Packs a binary that is already built: just rpm passes version, dist_dir & goarch.
Name: crampon
Version: %{version}
Release: 1
Summary: Builds Alpine Linux VM and container images from one TOML file
License: MIT
URL: https://github.com/defrostediceman/crampon
Packager: crampon authors
Recommends: shadow-utils

%description
%{summary}

%install
install -D -m 0755 %{dist_dir}/crampon-linux-%{goarch} %{buildroot}/usr/bin/crampon
install -D -m 0644 %{_sourcedir}/LICENSE %{buildroot}/usr/share/licenses/crampon/LICENSE

%files
/usr/bin/crampon
%license /usr/share/licenses/crampon/LICENSE
