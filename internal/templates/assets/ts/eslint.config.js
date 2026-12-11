// 由 `exdevai init --preset ts` 生成的 TypeScript 约束（flat config）。
// 依赖: pnpm add -D eslint typescript typescript-eslint
// 与 exdevai 的 ts-* 内置规则互补：行级字面量交给 exdevai check，需要语法/类型信息的交给这里。
import tseslint from "typescript-eslint"

const restrictedImportMessage = "请使用 es-toolkit：isXxx 从 es-toolkit/predicate，defaultTo / has 等从 es-toolkit/compat"
const nilCompare = "[operator=/^[!=]==?$/]"

export default tseslint.config(
  { ignores: ["**/dist/**", "**/node_modules/**", "**/coverage/**", "dev_temp/**"] },
  {
    files: ["**/*.{ts,tsx,mts,cts}"],
    extends: [tseslint.configs.base],
    languageOptions: {
      parserOptions: { projectService: true, tsconfigRootDir: import.meta.dirname },
    },
    rules: {
      // 布尔变量/参数/属性必须带 is / has / can / should 前缀（需要类型信息）
      "@typescript-eslint/naming-convention": [
        "error",
        {
          selector: ["variable", "parameter", "property", "parameterProperty", "classProperty"],
          types: ["boolean"],
          format: ["PascalCase"],
          prefix: ["is", "has", "can", "should"],
        },
      ],
      // 超过一个参数必须改用对象参数
      "max-params": ["error", 1],
      "no-restricted-imports": [
        "error",
        {
          paths: [
            { name: "lodash", message: restrictedImportMessage },
            { name: "lodash-es", message: restrictedImportMessage },
            { name: "underscore", message: restrictedImportMessage },
            { name: "es-toolkit", message: "不要从根入口导入；" + restrictedImportMessage },
          ],
          patterns: [{ group: ["lodash/*", "lodash-es/*", "underscore/*"], message: restrictedImportMessage }],
        },
      ],
      "no-restricted-syntax": [
        "error",
        { selector: "UnaryExpression[operator='typeof']", message: "禁止 typeof 判断类型；请用 es-toolkit/predicate 的 isXxx" },
        { selector: "LogicalExpression[operator='??']", message: "禁止 ??；请用 es-toolkit/compat 的 defaultTo" },
        { selector: "AssignmentExpression[operator='??=']", message: "禁止 ??=；请用 es-toolkit/compat 的 defaultTo" },
        { selector: "VariableDeclarator > LogicalExpression[operator='||']", message: "禁止用 || 做赋值兜底；请用 defaultTo" },
        { selector: "AssignmentExpression > LogicalExpression[operator='||']", message: "禁止用 || 做赋值兜底；请用 defaultTo" },
        { selector: "BinaryExpression[operator='in']", message: "禁止 in 运算符（会查原型链）；检查自身属性请用 es-toolkit/compat 的 has" },
        { selector: `BinaryExpression${nilCompare} > Identifier[name='undefined']`, message: "禁止与 undefined 比较；请用 isNil / isNotNil" },
        { selector: `BinaryExpression${nilCompare} > Literal[raw='null']`, message: "禁止与 null 比较；请用 isNil / isNotNil" },
        { selector: "UnaryExpression[operator='!'] > CallExpression[callee.type='Identifier'][callee.name='isNil']", message: "禁止 !isNil(x)；请用 isNotNil" },
        // esquery 会把缺失属性 stringify 成 'undefined'，匹配 *.name='undefined' 前必须先限定 *.type='Identifier'
        { selector: "AssignmentExpression[right.type='Identifier'][right.name='undefined']", message: "主动赋空值请写 void 0" },
        { selector: "VariableDeclarator[init.type='Identifier'][init.name='undefined']", message: "主动赋空值请写 void 0" },
        { selector: "PropertyDefinition[value.type='Identifier'][value.name='undefined']", message: "主动赋空值请写 void 0" },
        { selector: "AssignmentPattern[right.type='Identifier'][right.name='undefined']", message: "主动赋空值请写 void 0" },
      ],
    },
  },
)
