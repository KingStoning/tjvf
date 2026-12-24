import i18n from "i18next";
import { initReactI18next } from "react-i18next";
import { safeLocalStorage } from "@/lib/storage";
import enUS from "./locales/en-US.json";
import zhCN from "./locales/zh-CN.json";

export const LANGUAGES = ["zh-CN", "en-US"] as const;
const DEFAULT_LANGUAGE = "zh-CN";

const stored = safeLocalStorage.getItem("language");

i18n.use(initReactI18next).init({
	resources: {
		"zh-CN": { translation: zhCN },
		"en-US": { translation: enUS },
	},
	lng: LANGUAGES.find((code) => code === stored) ?? DEFAULT_LANGUAGE,
	fallbackLng: DEFAULT_LANGUAGE,
	interpolation: {
		escapeValue: false, // React 渲染时已转义
	},
});

const syncDocumentLanguage = (language: string) => {
	document.documentElement.lang = language;
};
syncDocumentLanguage(i18n.language);

i18n.on("languageChanged", (language) => {
	safeLocalStorage.setItem("language", language);
	syncDocumentLanguage(language);
});

export default i18n;
