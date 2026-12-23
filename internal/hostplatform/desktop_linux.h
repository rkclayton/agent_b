#ifndef AGENTB_DESKTOP_LINUX_H
#define AGENTB_DESKTOP_LINUX_H
int agentb_webkit_available(unsigned *, unsigned *, unsigned *);
int agentb_webkit_run(const char *, const char *, const char *, int *, int *);
int agentb_webkit_action(int, const char *);
int agentb_webkit_visible(void);
int agentb_webkit_active(void);
#endif
