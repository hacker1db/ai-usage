import { globalIgnores } from "eslint/config";
import jsonc from "eslint-plugin-jsonc";

export default [
  globalIgnores(["!**/.*", "**/node_modules/"]),
  ...jsonc.configs["recommended-with-json"].map((config) => ({ ...config, files: ["**/*.json"] })),
];
