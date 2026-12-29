//go:build linux && cgo && linuxdesktop

#include "desktop_unix.h"
#include <dlfcn.h>
#include <pthread.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

extern void agentbWindowCloseRequested(void);
extern char *agentbBrowserFailureScript(char *);
typedef void object;
static void *gtk, *webkit;
static int (*gtk_init_check_fn)(int *, char ***);
static object *(*gtk_window_new_fn)(int);
static void (*gtk_window_set_title_fn)(object *, const char *);
static void (*gtk_window_set_default_size_fn)(object *, int, int);
static void (*gtk_window_get_size_fn)(object *, int *, int *);
static void (*gtk_window_set_icon_name_fn)(object *, const char *);
static void (*gtk_widget_set_size_request_fn)(object *, int, int);
static void (*gtk_container_add_fn)(object *, object *);
static void (*gtk_widget_show_all_fn)(object *);
static void (*gtk_widget_destroy_fn)(object *);
static void (*gtk_window_iconify_fn)(object *);
static void (*gtk_window_maximize_fn)(object *);
static void (*gtk_window_unmaximize_fn)(object *);
static int (*gtk_window_is_maximized_fn)(object *);
static int (*gtk_window_is_active_fn)(object *);
static void (*gtk_window_present_fn)(object *);
static void (*gtk_main_fn)(void);
static void (*gtk_main_quit_fn)(void);
static int (*gtk_show_uri_on_window_fn)(object *, const char *, unsigned, void **);
static unsigned long (*g_signal_connect_data_fn)(object *, const char *, void *, void *, void *, int);
static unsigned (*g_idle_add_fn)(int (*)(void *), void *);
static void (*g_object_unref_fn)(object *);
static unsigned (*webkit_get_major_version_fn)(void);
static unsigned (*webkit_get_minor_version_fn)(void);
static unsigned (*webkit_get_micro_version_fn)(void);
static object *(*webkit_website_data_manager_new_fn)(const char *, ...);
static object *(*webkit_web_context_new_with_website_data_manager_fn)(object *);
static object *(*webkit_web_view_new_with_context_fn)(object *);
static void (*webkit_web_view_load_uri_fn)(object *, const char *);
static const char *(*webkit_web_view_get_title_fn)(object *);
static object *(*webkit_navigation_policy_decision_get_navigation_action_fn)(object *);
static object *(*webkit_navigation_action_get_request_fn)(object *);
static const char *(*webkit_uri_request_get_uri_fn)(object *);
static void (*webkit_policy_decision_ignore_fn)(object *);
static void (*webkit_web_view_run_javascript_fn)(object *, const char *, void *, void *, void *);

#define LOAD(handle, name) do { *(void **)(&name##_fn) = dlsym(handle, #name); if (!name##_fn) return 0; } while (0)
static pthread_mutex_t loader = PTHREAD_MUTEX_INITIALIZER;
static int loaded;
static int load_runtime(void) {
    if (!gtk) gtk = dlopen("libgtk-3.so.0", RTLD_NOW | RTLD_LOCAL);
    if (!webkit) webkit = dlopen("libwebkit2gtk-4.1.so.0", RTLD_NOW | RTLD_LOCAL);
    if (!webkit) webkit = dlopen("libwebkit2gtk-4.0.so.37", RTLD_NOW | RTLD_LOCAL);
    if (!gtk || !webkit) return 0;
    LOAD(gtk, gtk_init_check); LOAD(gtk, gtk_window_new); LOAD(gtk, gtk_window_set_title);
    LOAD(gtk, gtk_window_set_default_size); LOAD(gtk, gtk_window_get_size); LOAD(gtk, gtk_window_set_icon_name); LOAD(gtk, gtk_widget_set_size_request);
    LOAD(gtk, gtk_container_add); LOAD(gtk, gtk_widget_show_all); LOAD(gtk, gtk_widget_destroy);
    LOAD(gtk, gtk_window_iconify); LOAD(gtk, gtk_window_maximize); LOAD(gtk, gtk_window_unmaximize);
    LOAD(gtk, gtk_window_is_maximized); LOAD(gtk, gtk_window_is_active); LOAD(gtk, gtk_window_present); LOAD(gtk, gtk_main); LOAD(gtk, gtk_main_quit);
    LOAD(gtk, gtk_show_uri_on_window); LOAD(gtk, g_signal_connect_data); LOAD(gtk, g_idle_add); LOAD(gtk, g_object_unref);
    LOAD(webkit, webkit_get_major_version); LOAD(webkit, webkit_get_minor_version); LOAD(webkit, webkit_get_micro_version);
    LOAD(webkit, webkit_website_data_manager_new); LOAD(webkit, webkit_web_context_new_with_website_data_manager);
    LOAD(webkit, webkit_web_view_new_with_context); LOAD(webkit, webkit_web_view_load_uri); LOAD(webkit, webkit_web_view_get_title);
    LOAD(webkit, webkit_navigation_policy_decision_get_navigation_action); LOAD(webkit, webkit_navigation_action_get_request);
    LOAD(webkit, webkit_uri_request_get_uri); LOAD(webkit, webkit_policy_decision_ignore);
    LOAD(webkit, webkit_web_view_run_javascript);
    return 1;
}
int agentb_webkit_available(unsigned *major, unsigned *minor, unsigned *micro) {
    pthread_mutex_lock(&loader);
    if (!loaded) loaded = load_runtime();
    if (loaded) { *major = webkit_get_major_version_fn(); *minor = webkit_get_minor_version_fn(); *micro = webkit_get_micro_version_fn(); }
    pthread_mutex_unlock(&loader);
    return loaded;
}

static pthread_mutex_t state = PTHREAD_MUTEX_INITIALIZER;
static object *window;
static int pending, scheduled, active, last_width, last_height;
static char pending_title[401];
static char *origin;
static size_t origin_length;

static int delete_window(object *widget, void *event, void *data) {
    (void)widget; (void)event; (void)data;
    agentbWindowCloseRequested();
    return 1;
}
static void destroyed(object *widget, void *data) {
    (void)data;
    gtk_window_get_size_fn(widget, &last_width, &last_height);
    pthread_mutex_lock(&state); window = NULL; pending = 0; scheduled = 0; active = 0; pthread_mutex_unlock(&state);
    gtk_main_quit_fn();
}
static void active_changed(object *widget, void *property, void *data) {
    (void)property; (void)data;
    int focused = gtk_window_is_active_fn(widget);
    pthread_mutex_lock(&state); active = focused; pthread_mutex_unlock(&state);
}
static void title_changed(object *view, void *property, void *data) {
    (void)property;
    const char *title = webkit_web_view_get_title_fn(view);
    if (title && (!strcmp(title, "Agent_b") || !strncmp(title, "Agent_b - ", 10))) gtk_window_set_title_fn(data, title);
}
static int local_uri(const char *uri) {
    return uri && !strncmp(uri, origin, origin_length) && (uri[origin_length] == '/' || uri[origin_length] == 0);
}
static int navigation_policy(object *view, object *decision, int type, void *data) {
    if (type != 0 && type != 1) return 0;
    object *navigation = webkit_navigation_policy_decision_get_navigation_action_fn(decision);
    if (!navigation) return 0;
    object *request = webkit_navigation_action_get_request_fn(navigation);
    const char *uri = request ? webkit_uri_request_get_uri_fn(request) : NULL;
    if (type == 0 && (local_uri(uri) || (uri && (!strncmp(uri, "about:blank", 11) || !strncmp(uri, "data:", 5))))) return 0;
    // External links open in the desktop's ordinary browser, outside the app's webview.
    if (uri && (!strncmp(uri, "https://", 8) || !strncmp(uri, "http://", 7)) && !gtk_show_uri_on_window_fn(data, uri, 0, NULL)) {
        char *script = agentbBrowserFailureScript((char *)uri);
        webkit_web_view_run_javascript_fn(view, script, NULL, NULL, NULL);
        free(script);
    }
    webkit_policy_decision_ignore_fn(decision);
    return 1;
}
static int apply_actions(void *unused) {
    (void)unused;
    pthread_mutex_lock(&state);
    object *current = window;
    int actions = pending; pending = 0; scheduled = 0;
    char title[sizeof pending_title]; memcpy(title, pending_title, sizeof title);
    pthread_mutex_unlock(&state);
    if (!current) return 0;
    if (actions & (1 << 4)) { gtk_widget_destroy_fn(current); return 0; }
    if (actions & (1 << 3)) agentbWindowCloseRequested();
    if (actions & (1 << 1)) gtk_window_iconify_fn(current);
    if (actions & (1 << 2)) {
        if (gtk_window_is_maximized_fn(current)) gtk_window_unmaximize_fn(current); else gtk_window_maximize_fn(current);
    }
    if (actions & (1 << 5)) gtk_window_set_title_fn(current, title);
    if (actions & (1 << 6)) gtk_window_present_fn(current);
    return 0;
}
int agentb_webkit_action(int action, const char *title) {
    pthread_mutex_lock(&state);
    if (!window) { pthread_mutex_unlock(&state); return 0; }
    if (action == 2) pending ^= 1 << action; else pending |= 1 << action;
    if (action == 5) snprintf(pending_title, sizeof pending_title, "%s", title);
    if (!scheduled) { scheduled = 1; g_idle_add_fn(apply_actions, NULL); }
    pthread_mutex_unlock(&state);
    return 1;
}
int agentb_webkit_visible(void) {
    pthread_mutex_lock(&state); int visible = window != NULL; pthread_mutex_unlock(&state); return visible;
}
int agentb_webkit_active(void) {
    pthread_mutex_lock(&state); int focused = active; pthread_mutex_unlock(&state); return focused;
}
int agentb_webkit_run(const char *url, const char *data, const char *title, int *width, int *height) {
    unsigned major, minor, micro;
    if (!agentb_webkit_available(&major, &minor, &micro)) return 1;
    if (!gtk_init_check_fn(NULL, NULL)) return 2;
    const char *scheme = strstr(url, "://");
    const char *path = scheme ? strchr(scheme + 3, '/') : NULL;
    if (!path) return 3;
    origin_length = (size_t)(path - url);
    origin = strndup(url, origin_length);
    if (!origin) return 3;
    object *manager = webkit_website_data_manager_new_fn("base-data-directory", data, "base-cache-directory", data, NULL);
    object *context = manager ? webkit_web_context_new_with_website_data_manager_fn(manager) : NULL;
    object *view = context ? webkit_web_view_new_with_context_fn(context) : NULL;
    if (context) g_object_unref_fn(context);
    if (manager) g_object_unref_fn(manager);
    if (!view) { free(origin); origin = NULL; return 3; }
    object *created = gtk_window_new_fn(0);
    if (!created) { g_object_unref_fn(view); free(origin); origin = NULL; return 3; }
    gtk_window_set_title_fn(created, title);
    gtk_window_set_icon_name_fn(created, "agentb");
    gtk_window_set_default_size_fn(created, *width, *height);
    gtk_widget_set_size_request_fn(view, 304, 254);
    g_signal_connect_data_fn(created, "delete-event", delete_window, NULL, NULL, 0);
    g_signal_connect_data_fn(created, "destroy", destroyed, NULL, NULL, 0);
    g_signal_connect_data_fn(created, "notify::is-active", active_changed, NULL, NULL, 0);
    g_signal_connect_data_fn(view, "notify::title", title_changed, created, NULL, 0);
    g_signal_connect_data_fn(view, "decide-policy", navigation_policy, created, NULL, 0);
    gtk_container_add_fn(created, view);
    webkit_web_view_load_uri_fn(view, url);
    gtk_widget_show_all_fn(created);
    pthread_mutex_lock(&state); window = created; pthread_mutex_unlock(&state);
    gtk_main_fn();
    if (last_width > 0 && last_height > 0) { *width = last_width; *height = last_height; }
    free(origin); origin = NULL;
    return 0;
}
