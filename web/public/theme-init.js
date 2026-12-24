// 首次绘制前套用已保存的主题，避免闪烁。逻辑与 src/components/ThemeProvider.tsx 一致。
(() => {
	const storageKey = "vite-ui-theme";
	const root = document.documentElement;
	const mediaQuery = window.matchMedia("(prefers-color-scheme: dark)");

	const resolveTheme = (theme) =>
		theme === "system" ? (mediaQuery.matches ? "dark" : "light") : theme;

	function updateThemeColor(nextTheme) {
		const themeColor =
			nextTheme === "dark" ? "hsl(30 15% 8%)" : "hsl(0 0% 98%)";
		let meta = document.querySelector('meta[name="theme-color"]');

		if (!meta) {
			meta = document.createElement("meta");
			meta.setAttribute("name", "theme-color");
			document.head.appendChild(meta);
		}

		meta.setAttribute("content", themeColor);
	}

	function applyResolvedTheme(resolvedTheme) {
		root.classList.remove("light", "dark");
		root.classList.add(resolvedTheme);
		root.style.colorScheme = resolvedTheme;
		root.style.backgroundColor =
			resolvedTheme === "dark" ? "hsl(30 15% 8%)" : "hsl(0 0% 98%)";
		updateThemeColor(resolvedTheme);
	}

	let theme = "system";

	try {
		const storedTheme = localStorage.getItem(storageKey);
		if (
			storedTheme === "light" ||
			storedTheme === "dark" ||
			storedTheme === "system"
		) {
			theme = storedTheme;
		}
	} catch (_e) {
		theme = "system";
	}

	applyResolvedTheme(resolveTheme(theme));

	root.toggleAttribute("data-initial-home", location.pathname === "/");
	root.toggleAttribute(
		"data-initial-detail",
		/^\/server\/[^/]+\/?$/.test(location.pathname),
	);
})();
