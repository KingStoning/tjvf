// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { Bell, Home, Moon, Sun, SunMoon } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import {
	CommandDialog,
	CommandEmpty,
	CommandGroup,
	CommandInput,
	CommandItem,
	CommandList,
	CommandSeparator,
} from "@/components/ui/command";
import { STATE_META } from "@/features/servers/node-state";
import { useCommand } from "@/hooks/use-command";
import { useNodes } from "@/hooks/use-monitoring";
import { useTheme } from "@/hooks/use-theme";
import { useOpenNode } from "@/lib/navigation";
import { cn } from "@/lib/utils";

export function DashCommand() {
	const { isOpen, closeCommand, toggleCommand } = useCommand();
	const [search, setSearch] = useState("");
	const navigate = useNavigate();
	const openNode = useOpenNode();
	const { t } = useTranslation();
	const { setTheme } = useTheme();
	const { data } = useNodes();

	useEffect(() => {
		const down = (e: KeyboardEvent) => {
			if (e.key === "k" && (e.metaKey || e.ctrlKey)) {
				e.preventDefault();
				toggleCommand();
			}
		};
		document.addEventListener("keydown", down);
		return () => document.removeEventListener("keydown", down);
	}, [toggleCommand]);

	const shortcuts = useMemo(
		() => [
			{
				keywords: ["home"],
				icon: <Home />,
				label: t("command.home"),
				action: () => navigate("/"),
			},
			{
				keywords: ["alerts"],
				icon: <Bell />,
				label: t("alerts.title"),
				action: () => navigate("/alerts"),
			},
			{
				keywords: ["light", "theme"],
				icon: <Sun />,
				label: t("command.light"),
				action: () => setTheme("light"),
			},
			{
				keywords: ["dark", "theme"],
				icon: <Moon />,
				label: t("command.dark"),
				action: () => setTheme("dark"),
			},
			{
				keywords: ["system", "theme"],
				icon: <SunMoon />,
				label: t("command.system"),
				action: () => setTheme("system"),
			},
		],
		[navigate, setTheme, t],
	);

	return (
		<CommandDialog
			title={t("command.title")}
			open={isOpen}
			onOpenChange={closeCommand}
		>
			<CommandInput
				placeholder={t("command.placeholder")}
				value={search}
				onValueChange={setSearch}
			/>
			<CommandList className="border-t">
				<CommandEmpty>{t("command.empty")}</CommandEmpty>
				{isOpen && data && data.items.length > 0 && (
					<CommandGroup heading={t("command.devices")}>
						{data.items.map((node) => (
							<CommandItem
								key={node.id}
								value={node.id}
								keywords={[node.name]}
								onSelect={() => {
									openNode(node.id);
									closeCommand();
								}}
							>
								<span
									aria-hidden="true"
									className={cn(
										"h-2 w-2 shrink-0 self-center rounded-full",
										STATE_META[node.state].dot,
									)}
								/>
								<span className="min-w-0 truncate">{node.name}</span>
								<span className="ml-auto shrink-0 text-muted-foreground">
									{t(`state.${node.state}`)}
								</span>
							</CommandItem>
						))}
					</CommandGroup>
				)}
				<CommandSeparator />
				<CommandGroup heading={t("command.shortcuts")}>
					{shortcuts.map((item) => (
						<CommandItem
							key={item.label}
							value={item.label}
							keywords={item.keywords}
							onSelect={() => {
								item.action();
								closeCommand();
							}}
						>
							{item.icon}
							<span>{item.label}</span>
						</CommandItem>
					))}
				</CommandGroup>
			</CommandList>
		</CommandDialog>
	);
}
