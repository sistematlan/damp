#ifndef DAMP_COCOA_DARWIN_H
#define DAMP_COCOA_DARWIN_H

void dampRunCocoaDesktop(const char *urlStr, const void *pngBytes, int pngLen, const char *initialStatus);
void dampUpdateCocoaTrayAndRefresh(const char *statusStr, int reloadPage);

#endif
