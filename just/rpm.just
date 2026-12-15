# The Fedora RPMs

rpm_key := "packaging/RPM-GPG-KEY-defrostediceman"
nfpm := "go tool -modfile=tools/nfpm/go.mod nfpm"

# An RPM of each binary, added to checksums.txt. With RPM_SIGNING_KEY, the
# armoured private key whose public half is {{ rpm_key }}, they are signed.
[doc("Build an RPM of each binary, signed if RPM_SIGNING_KEY is set")]
[group('release')]
rpm: release
    #!/usr/bin/env bash
    set -euo pipefail
    v=$({{ just_executable() }} _package-version)
    epoch=$(git log -1 --format=%ct)
    rm -f dist/crampon-*.rpm
    # A release's RPMs are signed.
    [[ -n ${RPM_SIGNING_KEY:-} || $v == 0.0.0-dev ]] || { echo "RPM_SIGNING_KEY is not set: a release's RPMs are signed" >&2; exit 1; }
    trap 'rm -f -- dist/.nfpm-*.yaml' EXIT
    for a in amd64 arm64; do
        case $a in amd64) rpmarch=x86_64 ;; arm64) rpmarch=aarch64 ;; esac
        sed -e "s|@ARCH@|$a|" -e "s|@VERSION@|$v|" -e "s|@BIN@|dist/crampon-linux-$a|" packaging/nfpm.yaml > "dist/.nfpm-$a.yaml"
        just go env SOURCE_DATE_EPOCH="$epoch" {{ nfpm }} package -f "dist/.nfpm-$a.yaml" -p rpm -t "dist/crampon-$v-1.$rpmarch.rpm"
    done
    # nfpm cannot sign with a post-quantum key: the shared rpm-sign recipe does,
    # and checks each RPM against {{ rpm_key }}.
    if [[ -n ${RPM_SIGNING_KEY:-} ]]; then
        actions=$({{ just_executable() }} _actions)
        RPM_SIGN_TEST= {{ just_executable() }} --justfile "$actions/just/shared.just" --working-directory "{{ root }}" \
            rpm_key="{{ root }}/{{ rpm_key }}" rpm-sign dist
    fi
    just _checksums

# The RPMs hold only files under /usr, and this machine's one installs with
# dnf, which resolves what it needs, and runs in a clean Fedora. A signed RPM
# must verify with {{ rpm_key }}, which dnf then checks it against. Given a
# release's tag, the RPMs must be that release's, and signed.
[doc("Check the RPMs & install this machine's, as TAG's if given")]
[group('release')]
[positional-arguments]
rpm-check tag="":
    #!/usr/bin/env bash
    set -euo pipefail
    tag=${1:-}
    if [[ -n $tag ]]; then
        want=$(printf '%s\n' "dist/crampon-${tag#v}-1.aarch64.rpm" "dist/crampon-${tag#v}-1.x86_64.rpm")
        [[ $(ls dist/crampon-*.rpm) == "$want" ]] || { echo "dist does not hold exactly the RPMs of $tag" >&2; exit 1; }
    fi
    keys=()
    [[ ! -e {{ rpm_key }} ]] || keys=(-v "{{ root }}/{{ rpm_key }}:/key:ro,z")
    {{ runtime }} run --rm -e "RELEASE=$tag" -v "{{ root }}/dist:/rpms:ro,z" "${keys[@]}" {{ fedora_image }} bash -euo pipefail -c '
        shopt -s failglob
        [[ ! -e /key ]] || rpm --import /key
        check=0
        for r in /rpms/crampon-*.rpm; do
            if rpm -qlp --nosignature "$r" | grep -v "^/usr/"; then echo "$r: files outside /usr" >&2; exit 1; fi
            signature=$(rpm -qp --nosignature --qf "%{RSAHEADER:pgpsig}%{DSAHEADER:pgpsig}%{OPENPGP}" "$r")
            if [[ ! $signature =~ ^(\(none\))*$ ]]; then
                [[ -e /key ]] || { echo "$r is signed, but there is no {{ rpm_key }} to check it with" >&2; exit 1; }
                rpmkeys --checksig "$r" | grep -q "signatures OK" || { echo "$r: its signature does not verify with {{ rpm_key }}" >&2; rpmkeys --checksig -v "$r" >&2 || true; exit 1; }
                check=1
            elif [[ -e /key && -n $RELEASE ]]; then
                echo "$r is a release RPM with no signature" >&2; exit 1
            fi
        done
        dnf -q install -y --setopt=localpkg_gpgcheck=$check /rpms/crampon-*."$(uname -m)".rpm
        crampon --version
        test -s /usr/share/licenses/crampon/LICENSE
        if out=$(crampon update 2>&1) || [[ $out != *RPM* ]]; then echo "crampon update did not leave the RPM alone: $out" >&2; exit 1; fi
        echo "rpm-check: $(ls /rpms/crampon-*.rpm | wc -l) RPMs"'

# Signs the RPMs with a post-quantum key made for the occasion and checks them,
# as a release does with the real one.
[doc("Sign the RPMs with a throwaway key & check them")]
[group('release')]
rpm-sign-test:
    #!/usr/bin/env bash
    set -euo pipefail
    dir=$(mktemp -d dist/.sign-test.XXXXXX)
    trap 'rm -rf -- "$dir"' EXIT
    {{ runtime }} run --rm -v "{{ root }}/$dir:/out:z" {{ fedora_image }} bash -euo pipefail -c '
        dnf -q install -y sequoia-sq >/dev/null
        export HOME=$(mktemp -d)
        sq key generate --batch --own-key --without-password --profile rfc9580 --cipher-suite mldsa65-ed25519 \
            --can-sign --cannot-encrypt --cannot-authenticate --name "crampon rpm-sign-test" --expiration 1d \
            --output /out/private --rev-cert "$HOME/rev" 2>/dev/null
        sq key delete --cert-file /out/private --output /out/public 2>/dev/null'
    RPM_SIGNING_KEY=$(<"$dir/private") {{ just_executable() }} rpm_key="$dir/public" rpm
    {{ just_executable() }} rpm_key="$dir/public" rpm-check
    # Signed with a key that is now gone.
    rm -f dist/crampon-*.rpm
