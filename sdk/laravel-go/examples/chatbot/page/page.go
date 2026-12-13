// Package page holds the chatbot's page: plain HTML, CSS and JavaScript, with
// nothing to build.
package page

import "embed"

// Files are the files of the page.
//
//go:embed index.html style.css app.js
var Files embed.FS
