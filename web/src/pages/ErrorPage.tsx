// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";

/** 整页渲染失败时的兜底页面。不展示内部错误内容。 */
export default function ErrorPage() {
	const { t } = useTranslation();
	return (
		<div className="flex min-h-dvh flex-col items-center justify-center gap-4 p-4 text-center">
			<p className="text-xl text-muted-foreground">
				{t("error.somethingWentWrong")}
			</p>
			<Button onClick={() => window.location.reload()}>
				{t("error.reloadPage")}
			</Button>
		</div>
	);
}
