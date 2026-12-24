#!/bin/sh
# 扫描本项目与外部运行镜像，并生成软件物料清单（CycloneDX），结果在 dist/security/。
# 有可修复的高危或严重漏洞，且不在 deploy/trivyignore.yaml 中登记时返回失败。
# 用法：deploy/scripts/scan.sh [传给 docker run 的额外参数]
set -eu
cd "$(dirname "$0")/../.."
TRIVY=${TRIVY:-aquasec/trivy@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36}
version=$(sed -n 's/^LITEMON_VERSION=//p' deploy/.env.sample)
out=$PWD/dist/security
mkdir -p "$out"
trivy() {
	docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v litemon-trivy-cache:/root/.cache/trivy \
		-v "$out:/out" -v "$PWD/deploy/trivyignore.yaml:/ignore.yaml:ro" $extra "$TRIVY" image --quiet "$@"
}
extra="$*"
status=0
{
	for name in edge adapter identity operations provision backup gateway; do echo "litemon/$name:$version"; done
	sed -n 's/^运行 \([^ ]*\) \([^ ]*\)$/\1@\2/p' deploy/images.lock
} >"$out/images.txt"
while read -r image <&3; do
	name=$(echo "${image%@*}" | tr '/:' '--')
	trivy --format cyclonedx --output "/out/$name.cdx.json" "$image"
	if trivy --scanners vuln --severity HIGH,CRITICAL --ignore-unfixed --ignorefile /ignore.yaml --exit-code 1 --format table --output "/out/$name.txt" "$image"; then
		echo "通过  $image"
	else
		status=1
		echo "失败  $image"
		cat "$out/$name.txt"
	fi
done 3<"$out/images.txt"
exit $status
