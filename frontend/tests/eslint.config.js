// Catches names a module uses but does not define or import.
const globals = require('globals');

module.exports = [
  {
    files: ['../js/*.js', '../app.js'],
    languageOptions: {
      ecmaVersion: 2023,
      sourceType: 'module',
      globals: { ...globals.browser }
    },
    rules: { 'no-undef': 'error', 'no-unused-vars': ['warn', { args: 'none' }] }
  }
];
