// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { LanguageIcon } from "@heroicons/react/20/solid";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { LANGUAGES } from "@/i18n";
import { OptionMenu } from "./OptionMenu";

export function LanguageSwitcher() {
	const { t, i18n } = useTranslation();
	return (
		<OptionMenu
			trigger={
				<Button
					variant="outline"
					size="sm"
					className="rounded-full px-[9px] bg-white dark:bg-black"
				>
					<LanguageIcon className="size-4" />
					<span className="sr-only">{t("language.label")}</span>
				</Button>
			}
			options={LANGUAGES.map((code) => ({
				value: code,
				label: t(`language.${code}`),
			}))}
			value={i18n.language as (typeof LANGUAGES)[number]}
			onChange={(code) => void i18n.changeLanguage(code)}
			keepOpen
		/>
	);
}
