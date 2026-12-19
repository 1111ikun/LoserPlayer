// The emulator and several GLES drivers reject optional EGL context flags.
// Create a plain GLES context on a dedicated thread and render to the Android
// window directly. All render API calls including free belong to this thread.
#include <pthread.h>
#include <android/native_window_jni.h>
#include <EGL/egl.h>
#include <dlfcn.h>
#include "include-mpv/render.h"
#include "include-mpv/render_gl.h"

typedef struct {
    mpv_handle *handle;
    ANativeWindow *window;
    int64_t key, size;
    pthread_t thread;
    pthread_mutex_t lock;
    pthread_cond_t cond;
    int launched,ready,quit,pending,failed;
} Session;

static void *gl_proc(void *lib,const char *name) {
    void *fn=lib ? dlsym(lib,name) : NULL;
    return fn?fn:(void *)eglGetProcAddress(name);
}
static void redraw(void *opaque){
    Session *s=opaque;
    pthread_mutex_lock(&s->lock);
    s->pending=1;
    pthread_cond_signal(&s->cond);
    pthread_mutex_unlock(&s->lock);
}
static void *render_worker(void *opaque) {
    Session *s=opaque;
    EGLDisplay display=eglGetDisplay(EGL_DEFAULT_DISPLAY);
    EGLConfig config;
    EGLint count=0;
    EGLSurface target=EGL_NO_SURFACE;
    EGLContext context=EGL_NO_CONTEXT;
    mpv_render_context *renderer=NULL;
    void *gles=dlopen("libGLESv2.so",RTLD_LOCAL|RTLD_NOW);
    EGLint cfg[]={EGL_RENDERABLE_TYPE,EGL_OPENGL_ES2_BIT,EGL_SURFACE_TYPE,EGL_WINDOW_BIT,
                 EGL_RED_SIZE,8,EGL_GREEN_SIZE,8,EGL_BLUE_SIZE,8,EGL_NONE};
    if(display==EGL_NO_DISPLAY || !eglInitialize(display,NULL,NULL) ||
       !eglChooseConfig(display,cfg,&config,1,&count) || !count)goto end;
    EGLint format=0;
    if(eglGetConfigAttrib(display,config,EGL_NATIVE_VISUAL_ID,&format))
        ANativeWindow_setBuffersGeometry(s->window,0,0,format);
    target=eglCreateWindowSurface(display,config,s->window,NULL);
    if(target==EGL_NO_SURFACE)goto end;
    for(int major=3; major>=2 && context==EGL_NO_CONTEXT;major--){
        EGLint attr[]={EGL_CONTEXT_CLIENT_VERSION,major,EGL_NONE};
        context=eglCreateContext(display,config,EGL_NO_CONTEXT,attr);
    }
    if(context==EGL_NO_CONTEXT || !eglMakeCurrent(display,target,target,context))goto end;
    mpv_opengl_init_params gl={.get_proc_address=gl_proc,.get_proc_address_ctx=gles};
    mpv_render_param init[]={
        {MPV_RENDER_PARAM_API_TYPE,MPV_RENDER_API_TYPE_OPENGL},
        {MPV_RENDER_PARAM_OPENGL_INIT_PARAMS,&gl},{0}
    };
    if(mpv_render_context_create(&renderer,s->handle,init)<0)goto end;
    mpv_render_context_set_update_callback(renderer,redraw,s);
    pthread_mutex_lock(&s->lock);
    s->ready=1;
    pthread_cond_signal(&s->cond);
    while(!s->quit){
        while(!s->pending && !s->quit)pthread_cond_wait(&s->cond,&s->lock);
        if(s->quit)break;
        s->pending=0;
        pthread_mutex_unlock(&s->lock);
        mpv_render_context_update(renderer);
        EGLint w=0,h=0;
        eglQuerySurface(display,target,EGL_WIDTH,&w);
        eglQuerySurface(display,target,EGL_HEIGHT,&h);
        mpv_opengl_fbo fbo={.fbo=0,.w=w,.h=h,.internal_format=0};
        int flip=1;
        mpv_render_param draw[]={
            {MPV_RENDER_PARAM_OPENGL_FBO,&fbo},{MPV_RENDER_PARAM_FLIP_Y,&flip},{0}
        };
        if(w<=0 || h<=0 || mpv_render_context_render(renderer,draw)<0 || !eglSwapBuffers(display,target)){
            pthread_mutex_lock(&s->lock);
            s->failed=1;
            break;
        }
        pthread_mutex_lock(&s->lock);
    }
    pthread_mutex_unlock(&s->lock);
end:
    if(renderer){
        mpv_render_context_set_update_callback(renderer,NULL,NULL);
        mpv_render_context_free(renderer);
    }
    if(display!=EGL_NO_DISPLAY){
        eglMakeCurrent(display,EGL_NO_SURFACE,EGL_NO_SURFACE,EGL_NO_CONTEXT);
        if(context!=EGL_NO_CONTEXT)eglDestroyContext(display,context);
        if(target!=EGL_NO_SURFACE)eglDestroySurface(display,target);
    }
    eglReleaseThread();
    if(gles)dlclose(gles);
    pthread_mutex_lock(&s->lock);
    if(!s->ready)s->ready=-1;
    pthread_cond_signal(&s->cond);
    pthread_mutex_unlock(&s->lock);
    return NULL;
}
static int start_render(Session *s){
    if(pthread_create(&s->thread,NULL,render_worker,s)!=0)return 0;
    s->launched=1;
    pthread_mutex_lock(&s->lock);
    while(!s->ready)pthread_cond_wait(&s->cond,&s->lock);
    int ok=s->ready==1;
    pthread_mutex_unlock(&s->lock);
    return ok;
}
static void stop_render(Session *s){
    if(s->launched){
        pthread_mutex_lock(&s->lock);s->quit=1;pthread_cond_signal(&s->cond);pthread_mutex_unlock(&s->lock);
        pthread_join(s->thread,NULL);
    }
    if(s->window)ANativeWindow_release(s->window);
    pthread_cond_destroy(&s->cond);
    pthread_mutex_destroy(&s->lock);
}
