// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { Moon, Sun } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { Theme } from "@/components/ThemeProvider";
import { Button } from "@/components/ui/button";
import { useTheme } from "../hooks/use-theme";
import { OptionMenu } from "./OptionMenu";

const THEMES: Theme[] = ["light", "dark", "system"];

export function ModeToggle() {
	const { t } = useTranslation();
	const { setTheme, theme } = useTheme();
	return (
		<OptionMenu
			trigger={
				<Button
					variant="outline"
					size="sm"
					className="rounded-full px-[9px] bg-white dark:bg-black"
				>
					<Sun className="h-4 w-4 rotate-0 scale-100 transition-all dark:-rotate-90 dark:scale-0" />
					<Moon className="absolute h-4 w-4 rotate-90 scale-0 transition-all dark:rotate-0 dark:scale-100" />
					<span className="sr-only">{t("theme.label")}</span>
				</Button>
			}
			options={THEMES.map((value) => ({ value, label: t(`theme.${value}`) }))}
			value={theme}
			onChange={setTheme}
			keepOpen
		/>
	);
}
