// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "@/components/ui/button";

export default function NotFound({ message }: { message?: string }) {
	const { t } = useTranslation();
	return (
		<div className="flex  flex-col items-center justify-center">
			<div className="flex flex-col items-center gap-2 text-center">
				<h1 className="text-4xl font-semibold">404</h1>
				<p className="text-xl text-muted-foreground">
					{message ?? t("error.pageNotFound")}
				</p>
				<Button asChild className="mt-2">
					<Link to="/">{t("error.backToHome")}</Link>
				</Button>
			</div>
		</div>
	);
}
