import js from "@eslint/js";
import pluginVue from "eslint-plugin-vue";
import tseslint from "typescript-eslint";
import prettier from "eslint-config-prettier";
import globals from "globals";

export default [
  {
    ignores: ["**/node_modules/**", "**/dist/**", "third_party/**", "tests/e2e/node_modules/**", "web/admin/public/sw.js"],
  },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  ...pluginVue.configs["flat/essential"],
  {
    files: ["tests/e2e/**/*.mjs"],
    languageOptions: {
      globals: {
        ...globals.browser,
        ...globals.node,
        SceneManager: "readonly",
        Scene_Map: "readonly",
        Input: "readonly",
        DataManager: "readonly",
        StorageManager: "readonly",
        ConfigManager: "readonly",
        AudioManager: "readonly",
        $dataSystem: "readonly",
        $plugins: "readonly",
        $dataMap: "readonly",
        $dataMapInfos: "readonly",
        $gameMap: "readonly",
        $gameMessage: "readonly",
        $gameParty: "readonly",
        $gamePlayer: "readonly",
        $gameTemp: "readonly",
      },
    },
  },
  {
    files: [
      "web/admin/src/**/*.{ts,vue}",
      "web/admin/tests/**/*.ts",
      "web/admin/*.ts",
      "web/runtime/src/**/*.ts",
      "web/runtime/tests/**/*.ts",
      "tests/e2e/**/*.mjs",
    ],
    languageOptions: {
      globals: { ...globals.browser, ...globals.node },
      parserOptions: {
        parser: tseslint.parser,
        extraFileExtensions: [".vue"],
        sourceType: "module",
      },
    },
    rules: {
      "no-empty": ["error", { allowEmptyCatch: true }],
      "no-unused-vars": "off",
      "@typescript-eslint/no-unused-vars": ["warn", { argsIgnorePattern: "^_", varsIgnorePattern: "^_", caughtErrors: "none" }],
      "@typescript-eslint/no-explicit-any": "off",
      "@typescript-eslint/no-require-imports": "off",
      "@typescript-eslint/no-namespace": "off",
      "@typescript-eslint/no-unsafe-function-type": "off",
      "@typescript-eslint/no-unnecessary-type-constraint": "off",
      "no-control-regex": "off",
      "preserve-caught-error": "off",
      "no-useless-assignment": "warn",
      "vue/multi-word-component-names": "off",
    },
  },
  prettier,
];
