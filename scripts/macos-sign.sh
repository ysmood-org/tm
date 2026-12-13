#!/bin/sh
# Signs the macOS builds of tm with the project's own certificate.
#
# macOS remembers what the user allowed a program — its sessions reading
# ~/Downloads, say — against the program's signature. The one the Go linker
# leaves names the binary by its hash, so every release is a stranger, asked
# about again. The question is put on the Mac's own screen, where someone
# attached from another machine can't see it, and whatever touched the folder
# hangs until it is answered. Signed with a certificate — a self-signed one
# that nobody need trust will do — the binary is named "this identifier, signed
# with this certificate" instead, which is the same for every release.
#
#   macos-sign.sh new-cert <dir>   make the certificate, once: <dir>/sign.p12
#                                  and its password, to keep as the release's
#                                  secrets MACOS_SIGN_P12 and MACOS_SIGN_PASSWORD
#   macos-sign.sh keychain <dir>   put that certificate, from the environment
#                                  variables of those names, in a keychain under
#                                  <dir>, have it searched, and print
#                                  TM_SIGN_KEYCHAIN and TM_SIGN_IDENTITY for sign
#                                  to find it by; for the machine a release is
#                                  built on, whose keychains nobody else uses
#   macos-sign.sh sign <os> <path> sign the build at <path>, when <os> is darwin;
#                                  goreleaser runs this (see .goreleaser.yaml)
#
# The certificate must stay the one it is: a release signed with another is a
# stranger once more.
set -eu

# identifier is tm's name in its signature, the launchd agent's label.
identifier=io.github.ysmood.tm

# Apple's own, whatever else PATH has: its PKCS #12 files are ones macOS reads.
openssl=/usr/bin/openssl

new_cert() {
	dir=$1
	mkdir -p "$dir"
	chmod 700 "$dir"

	cat >"$dir/sign.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = tm release signing
[ext]
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
basicConstraints = critical, CA:false
EOF

	(
		umask 077

		# No newline after it: the file goes into a secret as it is.
		printf %s "$("$openssl" rand -hex 24)" >"$dir/password"

		# Twenty years: a signature made with a certificate that has since expired
		# no longer counts, and these carry no timestamp to say when they were made.
		"$openssl" req -x509 -newkey rsa:2048 -nodes -days 7300 -config "$dir/sign.cnf" \
			-keyout "$dir/sign.key" -out "$dir/sign.crt" 2>/dev/null
		"$openssl" pkcs12 -export -inkey "$dir/sign.key" -in "$dir/sign.crt" -name "tm release signing" \
			-passout "file:$dir/password" -out "$dir/sign.p12"
	)

	rm "$dir/sign.cnf" "$dir/sign.key"

	echo "made $dir/sign.p12, certificate $(fingerprint "$dir/sign.crt")"
	echo "keep it and its password as the release's secrets:"
	echo "  base64 <$dir/sign.p12 | gh secret set MACOS_SIGN_P12"
	echo "  gh secret set MACOS_SIGN_PASSWORD <$dir/password"
}

# fingerprint prints the SHA-1 of the certificate in a PEM file, which is how
# codesign and a signature's requirement name it.
fingerprint() {
	"$openssl" x509 -in "$1" -noout -fingerprint -sha1 | cut -d= -f2 | tr -d :
}

keychain() {
	dir=$1
	kc=$dir/tm-sign.keychain-db
	p12=$dir/tm-sign.p12

	: "${MACOS_SIGN_P12:?the base64 of the certificate, from new-cert}"
	: "${MACOS_SIGN_PASSWORD:?the password of the certificate, from new-cert}"

	(
		umask 077

		printf %s "$MACOS_SIGN_P12" | base64 -d >"$p12"
	)

	# The keychain takes the certificate's password as its own. It is unlocked,
	# and codesign let at the key, so that signing asks nobody anything.
	security create-keychain -p "$MACOS_SIGN_PASSWORD" "$kc"
	security set-keychain-settings "$kc"
	security unlock-keychain -p "$MACOS_SIGN_PASSWORD" "$kc"
	security import "$p12" -k "$kc" -P "$MACOS_SIGN_PASSWORD" -T /usr/bin/codesign >/dev/null
	security set-key-partition-list -S apple-tool:,apple: -s -k "$MACOS_SIGN_PASSWORD" "$kc" >/dev/null
	rm "$p12"

	# codesign finds an identity only in the keychains that are searched, whatever
	# keychain it is told to look in.
	security list-keychains -d user | sed -e 's/^[[:space:]]*"//' -e 's/"$//' >"$dir/tm-sign.list"

	set -- "$kc"

	while IFS= read -r searched; do
		set -- "$@" "$searched"
	done <"$dir/tm-sign.list"

	security list-keychains -d user -s "$@"
	rm "$dir/tm-sign.list"

	security find-certificate -p "$kc" >"$dir/tm-sign.crt"

	echo "TM_SIGN_KEYCHAIN=$kc"
	echo "TM_SIGN_IDENTITY=$(fingerprint "$dir/tm-sign.crt")"

	rm "$dir/tm-sign.crt"
}

sign() {
	os=$1
	path=$2

	if [ "$os" != darwin ]; then
		return
	fi

	if [ -z "${TM_SIGN_IDENTITY:-}" ]; then
		# A release left unsigned would cost every Mac what it was allowed.
		if [ -n "${GITHUB_ACTIONS:-}" ]; then
			echo "macos-sign: no certificate to sign $path with (see keychain)" >&2
			exit 1
		fi

		echo "macos-sign: no certificate (TM_SIGN_IDENTITY), so $path keeps the linker's signature" >&2

		return
	fi

	# No timestamp: it would take Apple's server to make one, and the certificate
	# outlives any release that matters.
	if ! codesign --force --sign "$TM_SIGN_IDENTITY" ${TM_SIGN_KEYCHAIN:+--keychain "$TM_SIGN_KEYCHAIN"} \
		--identifier "$identifier" --timestamp=none "$path"; then
		# Why not is in what the keychains hold, and what they make of it.
		security find-identity -p codesigning >&2
		exit 1
	fi

	# What macOS will know the binary by is what it must go on being known by.
	codesign --verify --strict \
		-R="identifier \"$identifier\" and certificate leaf = H\"$TM_SIGN_IDENTITY\"" "$path"
}

cmd=${1:-}
[ $# -gt 0 ] && shift

case "$cmd" in
new-cert) new_cert "$@" ;;
keychain) keychain "$@" ;;
sign) sign "$@" ;;
*)
	echo "usage: macos-sign.sh new-cert <dir> | keychain <dir> | sign <os> <path>" >&2
	exit 2
	;;
esac
