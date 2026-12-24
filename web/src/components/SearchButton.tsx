// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { MagnifyingGlassIcon } from "@heroicons/react/20/solid";
import { useTranslation } from "react-i18next";
import { useCommand } from "@/hooks/use-command";
import { Button } from "./ui/button";

export function SearchButton() {
	const { t } = useTranslation();
	const { openCommand } = useCommand();
	return (
		<Button
			variant="outline"
			size="sm"
			className="rounded-full px-[9px] bg-white dark:bg-black"
			onClick={openCommand}
			title={t("command.title")}
		>
			<MagnifyingGlassIcon className="size-4" />
			<span className="sr-only">{t("command.title")}</span>
		</Button>
	);
}
