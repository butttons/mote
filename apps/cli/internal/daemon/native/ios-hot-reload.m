#import <Foundation/Foundation.h>
#import <UIKit/UIKit.h>
#import <QuartzCore/QuartzCore.h>
#import <dlfcn.h>
#import <os/lock.h>
#import <mach/mach.h>
#import <mach/mach_time.h>
#import <mach-o/dyld.h>
#import <mach-o/loader.h>
#import <mach-o/nlist.h>
#import <sys/socket.h>
#import <netinet/in.h>
#import <netinet/tcp.h>
#import <arpa/inet.h>
#import <stdatomic.h>
#import <unistd.h>
#import <errno.h>
#import <string.h>
#import <stdlib.h>

typedef void *(*AGGraphCreateFn)(void);
typedef void *(*AGGraphCreateSharedFn)(void *parent);
typedef void (*AGGraphVoidFn)(void *graph);

extern void *AGGraphCreate(void) __attribute__((weak_import));
extern void *AGGraphCreateShared(void *parent) __attribute__((weak_import));
extern void AGGraphInvalidate(void *graph) __attribute__((weak_import));

#define DYLD_INTERPOSE(_replacement, _replacee) \
    __attribute__((used)) static struct { const void *replacement; const void *replacee; } _interpose_##_replacee \
    __attribute__((section("__DATA,__interpose"))) = { (const void *)(unsigned long)&_replacement, (const void *)(unsigned long)&_replacee };

static os_unfair_lock g_graphs_lock = OS_UNFAIR_LOCK_INIT;
static void *g_graphs[128];
static int g_graphs_count = 0;

static void track_graph(void *g) {
    if (!g) return;
    os_unfair_lock_lock(&g_graphs_lock);
    for (int i = 0; i < g_graphs_count; i++) {
        if (g_graphs[i] == g) {
            os_unfair_lock_unlock(&g_graphs_lock);
            return;
        }
    }
    if (g_graphs_count < 128) {
        g_graphs[g_graphs_count++] = g;
    }
    os_unfair_lock_unlock(&g_graphs_lock);
}

static void untrack_graph(void *g) {
    if (!g) return;
    os_unfair_lock_lock(&g_graphs_lock);
    for (int i = 0; i < g_graphs_count; i++) {
        if (g_graphs[i] == g) {
            g_graphs[i] = g_graphs[--g_graphs_count];
            break;
        }
    }
    os_unfair_lock_unlock(&g_graphs_lock);
}

static void *my_AGGraphCreate(void) {
    if (!AGGraphCreate) return NULL;
    void *g = AGGraphCreate();
    track_graph(g);
    return g;
}

static void *my_AGGraphCreateShared(void *parent) {
    if (!AGGraphCreateShared) return NULL;
    void *g = AGGraphCreateShared(parent);
    track_graph(g);
    return g;
}

static void my_AGGraphInvalidate(void *graph) {
    untrack_graph(graph);
    if (AGGraphInvalidate) {
        AGGraphInvalidate(graph);
    }
}

DYLD_INTERPOSE(my_AGGraphCreate, AGGraphCreate)
DYLD_INTERPOSE(my_AGGraphCreateShared, AGGraphCreateShared)
DYLD_INTERPOSE(my_AGGraphInvalidate, AGGraphInvalidate)

static double now_ms(void) {
    static mach_timebase_info_data_t tb = {0, 0};
    if (tb.denom == 0) mach_timebase_info(&tb);
    uint64_t t = mach_absolute_time();
    return (double)t * (double)tb.numer / (double)tb.denom / 1e6;
}

static inline uint64_t fnv1a_64(const char *s) {
    uint64_t h = 14695981039346656037ULL;
    while (*s) {
        h ^= (uint8_t)(*s++);
        h *= 1099511628211ULL;
    }
    return h ? h : 1ULL;
}

typedef struct {
    const char *name;
    void *addr;
    uint64_t hash;
} PatchSym;

typedef struct {
    PatchSym *buckets;
    size_t mask;
} PatchSymTable;

static BOOL init_patch_sym_table(PatchSymTable *tbl, const PatchSym *syms, size_t count) {
    size_t cap = 64;
    while (cap < count * 2) {
        cap <<= 1;
    }
    PatchSym *buckets = (PatchSym *)calloc(cap, sizeof(PatchSym));
    if (!buckets) {
        tbl->buckets = NULL;
        tbl->mask = 0;
        return NO;
    }
    size_t mask = cap - 1;
    for (size_t i = 0; i < count; i++) {
        size_t idx = (size_t)syms[i].hash & mask;
        while (buckets[idx].name != NULL) {
            if (buckets[idx].hash == syms[i].hash && strcmp(buckets[idx].name, syms[i].name) == 0) {
                buckets[idx].addr = syms[i].addr;
                break;
            }
            idx = (idx + 1) & mask;
        }
        if (buckets[idx].name == NULL) {
            buckets[idx] = syms[i];
        }
    }
    tbl->buckets = buckets;
    tbl->mask = mask;
    return YES;
}

static inline void *lookup_patch_sym_fast(const PatchSymTable *tbl, const char *name, uint64_t hash) {
    if (!tbl->buckets) return NULL;
    size_t idx = (size_t)hash & tbl->mask;
    for (;;) {
        const PatchSym *e = &tbl->buckets[idx];
        if (!e->name) return NULL;
        if (e->hash == hash && strcmp(e->name, name) == 0) {
            return e->addr;
        }
        idx = (idx + 1) & tbl->mask;
    }
}

static void *find_symbol_in_image_symtab(uint32_t img_idx, const char *target_name) {
    const struct mach_header_64 *hdr = (const struct mach_header_64 *)_dyld_get_image_header(img_idx);
    if (!hdr) return NULL;
    intptr_t slide = _dyld_get_image_vmaddr_slide(img_idx);

    const struct symtab_command *symtab_cmd = NULL;
    const struct segment_command_64 *linkedit_seg = NULL;

    uintptr_t cur = (uintptr_t)(hdr + 1);
    for (uint32_t i = 0; i < hdr->ncmds; i++) {
        const struct load_command *lc = (const struct load_command *)cur;
        if (lc->cmd == LC_SYMTAB) {
            symtab_cmd = (const struct symtab_command *)lc;
        } else if (lc->cmd == LC_SEGMENT_64) {
            const struct segment_command_64 *seg = (const struct segment_command_64 *)lc;
            if (strcmp(seg->segname, SEG_LINKEDIT) == 0) {
                linkedit_seg = seg;
            }
        }
        cur += lc->cmdsize;
    }

    if (!symtab_cmd || !linkedit_seg) return NULL;
    uintptr_t linkedit_base = (uintptr_t)slide + linkedit_seg->vmaddr - linkedit_seg->fileoff;
    const struct nlist_64 *syms = (const struct nlist_64 *)(linkedit_base + symtab_cmd->symoff);
    const char *strtab = (const char *)(linkedit_base + symtab_cmd->stroff);

    for (uint32_t i = 0; i < symtab_cmd->nsyms; i++) {
        const struct nlist_64 *nl = &syms[i];
        if ((nl->n_type & N_TYPE) != N_SECT) continue;
        if (nl->n_type & N_STAB) continue;
        const char *name = strtab + nl->n_un.n_strx;
        if (name && strcmp(name, target_name) == 0) {
            return (void *)(nl->n_value + (uint64_t)slide);
        }
    }
    return NULL;
}

static const char *cached_bundle_path(size_t *out_len) {
    static char *s_path = NULL;
    static size_t s_len = 0;
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        NSString *bp = NSBundle.mainBundle.bundlePath;
        if (bp.length > 0) {
            s_path = strdup(bp.UTF8String);
            if (s_path) s_len = strlen(s_path);
        }
    });
    if (out_len) *out_len = s_len;
    return s_path;
}

static BOOL is_app_image_name(const char *img) {
    if (!img) return NO;
    if (strstr(img, ".debug.dylib") != NULL) return YES;
    size_t blen = 0;
    const char *bpath = cached_bundle_path(&blen);
    if (bpath && blen > 0 && strncmp(img, bpath, blen) == 0) {
        return YES;
    }
    return NO;
}

static int resolve_hidden_stubs(void *handle, NSString **outFirstMissing) {
    uint64_t *count_ptr = (uint64_t *)dlsym(handle, "mote_hidden_count");
    const char **names = (const char **)dlsym(handle, "mote_hidden_names");
    void **ptrs = (void **)dlsym(handle, "mote_hidden_ptrs");
    if (!count_ptr || !names || !ptrs || *count_ptr == 0) return 0;

    static int s_primary_idx = -2;
    uint32_t img_count = _dyld_image_count();
    if (s_primary_idx == -2) {
        s_primary_idx = -1;
        for (uint32_t i = 0; i < img_count; i++) {
            const char *img = _dyld_get_image_name(i);
            if (img && strstr(img, ".debug.dylib") != NULL) {
                s_primary_idx = (int)i;
                break;
            }
        }
        if (s_primary_idx < 0) {
            NSString *execPath = NSBundle.mainBundle.executablePath;
            if (execPath.length > 0) {
                const char *execC = execPath.UTF8String;
                for (uint32_t i = 0; i < img_count; i++) {
                    const char *img = _dyld_get_image_name(i);
                    if (img && strcmp(img, execC) == 0) {
                        s_primary_idx = (int)i;
                        break;
                    }
                }
            }
        }
    }

    int resolved = 0;
    for (uint64_t i = 0; i < *count_ptr; i++) {
        if (!names[i]) continue;
        void *addr = NULL;
        if (s_primary_idx >= 0 && (uint32_t)s_primary_idx < img_count) {
            addr = find_symbol_in_image_symtab((uint32_t)s_primary_idx, names[i]);
        }
        if (!addr) {
            for (uint32_t j = 0; j < img_count && !addr; j++) {
                const char *img = _dyld_get_image_name(j);
                if (is_app_image_name(img) && (int)j != s_primary_idx) {
                    addr = find_symbol_in_image_symtab(j, names[i]);
                }
            }
        }
        if (addr) {
            ptrs[i] = addr;
            resolved++;
        } else if (outFirstMissing && !*outFirstMissing) {
            *outFirstMissing = [NSString stringWithUTF8String:names[i]];
        }
    }
    return resolved;
}

static int find_image_index_by_path(const char *path) {
    uint32_t count = _dyld_image_count();
    for (int i = (int)count - 1; i >= 0; i--) {
        const char *img = _dyld_get_image_name((uint32_t)i);
        if (img && strcmp(img, path) == 0) {
            return i;
        }
    }
    char resolved[PATH_MAX];
    if (realpath(path, resolved)) {
        for (int i = (int)count - 1; i >= 0; i--) {
            const char *img = _dyld_get_image_name((uint32_t)i);
            if (img && strcmp(img, resolved) == 0) {
                return i;
            }
        }
    }
    const char *base = strrchr(path, '/');
    base = base ? base + 1 : path;
    for (int i = (int)count - 1; i >= 0; i--) {
        const char *img = _dyld_get_image_name((uint32_t)i);
        if (img && strstr(img, base) != NULL) {
            return i;
        }
    }
    return -1;
}

static BOOL should_skip_swift_symbol(const char *name) {
    if (!name || name[0] == '\0') return YES;
    if (strncmp(name, "_$s", 3) != 0) return YES;
    size_t len = strlen(name);
    if (len >= 2) {
        const char *s2 = name + len - 2;
        if (strcmp(s2, "Ma") == 0 ||
            strcmp(s2, "Wl") == 0 ||
            strcmp(s2, "WT") == 0 ||
            strcmp(s2, "TW") == 0 ||
            strcmp(s2, "TM") == 0 ||
            strcmp(s2, "WP") == 0) {
            return YES;
        }
    }
    if (len >= 4) {
        const char *s4 = name + len - 4;
        if (strcmp(s4, "QOMg") == 0 || strcmp(s4, "QOMh") == 0) {
            return YES;
        }
    }
    return NO;
}

static void collect_patch_symbols(uint32_t img_idx, PatchSym **out_syms, size_t *out_count) {
    const struct mach_header_64 *hdr = (const struct mach_header_64 *)_dyld_get_image_header(img_idx);
    if (!hdr) {
        *out_syms = NULL;
        *out_count = 0;
        return;
    }
    intptr_t slide = _dyld_get_image_vmaddr_slide(img_idx);

    const struct symtab_command *symtab_cmd = NULL;
    const struct segment_command_64 *linkedit_seg = NULL;
    uint8_t text_sect_idx = 0;
    uint8_t cur_sect_idx = 0;

    uintptr_t cur = (uintptr_t)(hdr + 1);
    for (uint32_t i = 0; i < hdr->ncmds; i++) {
        const struct load_command *lc = (const struct load_command *)cur;
        if (lc->cmd == LC_SYMTAB) {
            symtab_cmd = (const struct symtab_command *)lc;
        } else if (lc->cmd == LC_SEGMENT_64) {
            const struct segment_command_64 *seg = (const struct segment_command_64 *)lc;
            if (strcmp(seg->segname, SEG_LINKEDIT) == 0) {
                linkedit_seg = seg;
            }
            const struct section_64 *sects = (const struct section_64 *)(seg + 1);
            for (uint32_t s = 0; s < seg->nsects; s++) {
                cur_sect_idx++;
                if (strcmp(seg->segname, "__TEXT") == 0 && strcmp(sects[s].sectname, "__text") == 0) {
                    text_sect_idx = cur_sect_idx;
                }
            }
        }
        cur += lc->cmdsize;
    }

    if (!symtab_cmd || !linkedit_seg || text_sect_idx == 0) {
        *out_syms = NULL;
        *out_count = 0;
        return;
    }

    uintptr_t linkedit_base = (uintptr_t)slide + linkedit_seg->vmaddr - linkedit_seg->fileoff;
    const struct nlist_64 *syms = (const struct nlist_64 *)(linkedit_base + symtab_cmd->symoff);
    const char *strtab = (const char *)(linkedit_base + symtab_cmd->stroff);

    size_t cap = 128;
    size_t n = 0;
    PatchSym *arr = (PatchSym *)malloc(cap * sizeof(PatchSym));
    if (!arr) {
        *out_syms = NULL;
        *out_count = 0;
        return;
    }

    for (uint32_t i = 0; i < symtab_cmd->nsyms; i++) {
        const struct nlist_64 *nl = &syms[i];
        uint8_t type = nl->n_type & N_TYPE;
        if (type != N_SECT) continue;
        if (!(nl->n_type & N_EXT)) continue;
        if (nl->n_type & N_STAB) continue;
        if (nl->n_sect != text_sect_idx) continue;

        const char *name = strtab + nl->n_un.n_strx;
        if (should_skip_swift_symbol(name)) continue;

        if (n == cap) {
            cap *= 2;
            PatchSym *tmp = (PatchSym *)realloc(arr, cap * sizeof(PatchSym));
            if (!tmp) break;
            arr = tmp;
        }
        arr[n].name = name;
        arr[n].addr = (void *)(nl->n_value + (uint64_t)slide);
        arr[n].hash = fnv1a_64(name);
        n++;
    }

    *out_syms = arr;
    *out_count = n;
}

typedef struct {
    void **slot;
    const char *name;
    uint64_t hash;
} GOTSlot;

typedef struct {
    const struct mach_header_64 *hdr;
    GOTSlot *slots;
    size_t count;
    BOOL valid;
} CachedImageGOT;

typedef struct {
    void **slot;
    void *old_addr;
} GOTUndoEntry;

typedef struct {
    GOTUndoEntry *items;
    size_t count;
    size_t cap;
    BOOL failed;
} GOTUndoLog;

static void record_got_undo(GOTUndoLog *log, void **slot, void *old_addr) {
    if (!log) return;
    if (log->count == log->cap) {
        size_t new_cap = log->cap ? log->cap * 2 : 128;
        GOTUndoEntry *grown = (GOTUndoEntry *)realloc(log->items, new_cap * sizeof(GOTUndoEntry));
        if (!grown) return;
        log->items = grown;
        log->cap = new_cap;
    }
    log->items[log->count].slot = slot;
    log->items[log->count].old_addr = old_addr;
    log->count++;
}

static void rollback_got_undo(const GOTUndoLog *log) {
    if (!log || !log->items) return;
    for (ssize_t i = (ssize_t)log->count - 1; i >= 0; i--) {
        *(log->items[i].slot) = log->items[i].old_addr;
    }
}

static CachedImageGOT *g_got_cache = NULL;
static size_t g_got_cache_cap = 0;

static const CachedImageGOT *get_or_build_image_got(uint32_t img_idx) {
    const struct mach_header_64 *hdr = (const struct mach_header_64 *)_dyld_get_image_header(img_idx);
    if (!hdr) return NULL;

    if ((size_t)img_idx >= g_got_cache_cap) {
        size_t new_cap = g_got_cache_cap ? g_got_cache_cap * 2 : 1024;
        while (new_cap <= (size_t)img_idx) new_cap *= 2;
        CachedImageGOT *grown = (CachedImageGOT *)realloc(g_got_cache, new_cap * sizeof(CachedImageGOT));
        if (!grown) return NULL;
        memset(grown + g_got_cache_cap, 0, (new_cap - g_got_cache_cap) * sizeof(CachedImageGOT));
        g_got_cache = grown;
        g_got_cache_cap = new_cap;
    }

    CachedImageGOT *entry = &g_got_cache[img_idx];
    if (entry->valid && entry->hdr == hdr) {
        return entry;
    }
    if (entry->slots) {
        free(entry->slots);
        entry->slots = NULL;
        entry->count = 0;
    }

    intptr_t slide = _dyld_get_image_vmaddr_slide(img_idx);
    const struct symtab_command *symtab_cmd = NULL;
    const struct dysymtab_command *dysymtab_cmd = NULL;
    const struct segment_command_64 *linkedit_seg = NULL;

    uintptr_t cur = (uintptr_t)(hdr + 1);
    for (uint32_t i = 0; i < hdr->ncmds; i++) {
        const struct load_command *lc = (const struct load_command *)cur;
        if (lc->cmd == LC_SYMTAB) {
            symtab_cmd = (const struct symtab_command *)lc;
        } else if (lc->cmd == LC_DYSYMTAB) {
            dysymtab_cmd = (const struct dysymtab_command *)lc;
        } else if (lc->cmd == LC_SEGMENT_64) {
            const struct segment_command_64 *seg = (const struct segment_command_64 *)lc;
            if (strcmp(seg->segname, SEG_LINKEDIT) == 0) {
                linkedit_seg = seg;
            }
        }
        cur += lc->cmdsize;
    }

    entry->hdr = hdr;
    entry->valid = YES;
    if (!symtab_cmd || !dysymtab_cmd || !linkedit_seg) {
        return entry;
    }

    uintptr_t linkedit_base = (uintptr_t)slide + linkedit_seg->vmaddr - linkedit_seg->fileoff;
    const struct nlist_64 *syms = (const struct nlist_64 *)(linkedit_base + symtab_cmd->symoff);
    const char *strtab = (const char *)(linkedit_base + symtab_cmd->stroff);
    const uint32_t *indirect_syms = (const uint32_t *)(linkedit_base + dysymtab_cmd->indirectsymoff);

    size_t cap = 256;
    size_t n = 0;
    GOTSlot *slots = (GOTSlot *)malloc(cap * sizeof(GOTSlot));
    if (!slots) return entry;

    cur = (uintptr_t)(hdr + 1);
    for (uint32_t i = 0; i < hdr->ncmds; i++) {
        const struct load_command *lc = (const struct load_command *)cur;
        if (lc->cmd == LC_SEGMENT_64) {
            const struct segment_command_64 *seg = (const struct segment_command_64 *)lc;
            const struct section_64 *sects = (const struct section_64 *)(seg + 1);
            for (uint32_t s = 0; s < seg->nsects; s++) {
                uint32_t stype = sects[s].flags & SECTION_TYPE;
                if (stype != S_NON_LAZY_SYMBOL_POINTERS && stype != S_LAZY_SYMBOL_POINTERS) continue;

                void **ptrs = (void **)((uintptr_t)slide + sects[s].addr);
                uint32_t nptrs = (uint32_t)(sects[s].size / sizeof(void *));
                uint32_t ind_off = sects[s].reserved1;

                for (uint32_t j = 0; j < nptrs; j++) {
                    uint32_t sym_idx = indirect_syms[ind_off + j];
                    if (sym_idx == INDIRECT_SYMBOL_ABS || sym_idx == INDIRECT_SYMBOL_LOCAL ||
                        sym_idx == (INDIRECT_SYMBOL_LOCAL | INDIRECT_SYMBOL_ABS)) {
                        continue;
                    }
                    if (sym_idx >= symtab_cmd->nsyms) continue;
                    const char *sym_name = strtab + syms[sym_idx].n_un.n_strx;
                    if (should_skip_swift_symbol(sym_name)) continue;

                    if (n == cap) {
                        cap *= 2;
                        GOTSlot *tmp = (GOTSlot *)realloc(slots, cap * sizeof(GOTSlot));
                        if (!tmp) break;
                        slots = tmp;
                    }
                    slots[n].slot = &ptrs[j];
                    slots[n].name = sym_name;
                    slots[n].hash = fnv1a_64(sym_name);
                    n++;
                }
            }
        }
        cur += lc->cmdsize;
    }

    entry->slots = slots;
    entry->count = n;
    return entry;
}

static int rebind_image_got_cached(uint32_t img_idx, const PatchSymTable *patch_tbl, GOTUndoLog *undo) {
    const CachedImageGOT *got = get_or_build_image_got(img_idx);
    if (!got || got->count == 0) return 0;

    static vm_size_t s_page_size = 0;
    if (s_page_size == 0) s_page_size = (vm_size_t)getpagesize();

    vm_address_t last_rw_page = 0;
    int count = 0;

    for (size_t i = 0; i < got->count; i++) {
        const GOTSlot *gs = &got->slots[i];
        void *new_addr = lookup_patch_sym_fast(patch_tbl, gs->name, gs->hash);
        if (new_addr && *(gs->slot) != new_addr) {
            vm_address_t page = (vm_address_t)((uintptr_t)(gs->slot) & ~(s_page_size - 1));
            if (page != last_rw_page) {
                kern_return_t kr = vm_protect(mach_task_self(), page, s_page_size, FALSE, VM_PROT_READ | VM_PROT_WRITE);
                if (kr != KERN_SUCCESS) {
                    kr = vm_protect(mach_task_self(), page, s_page_size, FALSE, VM_PROT_READ | VM_PROT_WRITE | VM_PROT_COPY);
                }
                if (kr != KERN_SUCCESS) {
                    if (undo) undo->failed = YES;
                    return count;
                }
                last_rw_page = page;
            }
            void *prev = *(gs->slot);
            record_got_undo(undo, gs->slot, prev);
            *(gs->slot) = new_addr;
            count++;
        }
    }
    return count;
}

// Track base app images + active (non-superseded) patches so repeated hot
// reloads stay strictly O(1) instead of rescanning every historical patch_k.dylib.
typedef struct {
    uint32_t img_idx;
    int live_sym_count;
} LoadedPatchRecord;

typedef struct {
    uint64_t hash;
    char *name;
    int owner_patch_id;
} SymOwnerEntry;

static uint32_t *g_base_images = NULL;
static size_t g_base_images_count = 0;
static BOOL g_base_images_discovered = NO;

static LoadedPatchRecord *g_patches = NULL;
static size_t g_patches_count = 0;
static size_t g_patches_cap = 0;

static SymOwnerEntry *g_owner_buckets = NULL;
static size_t g_owner_cap = 0;
static size_t g_owner_used = 0;

static void ensure_owner_table_capacity(size_t add_count) {
    size_t needed = (g_owner_used + add_count + 1) * 2;
    if (g_owner_cap >= needed && g_owner_cap >= 256) return;
    size_t new_cap = g_owner_cap ? g_owner_cap * 2 : 512;
    while (new_cap < needed) new_cap <<= 1;

    SymOwnerEntry *new_buckets = (SymOwnerEntry *)calloc(new_cap, sizeof(SymOwnerEntry));
    if (!new_buckets) return;
    size_t mask = new_cap - 1;
    for (size_t i = 0; i < g_owner_cap; i++) {
        if (!g_owner_buckets[i].name) continue;
        size_t idx = (size_t)g_owner_buckets[i].hash & mask;
        while (new_buckets[idx].name != NULL) {
            idx = (idx + 1) & mask;
        }
        new_buckets[idx] = g_owner_buckets[i];
    }
    free(g_owner_buckets);
    g_owner_buckets = new_buckets;
    g_owner_cap = new_cap;
}

static int register_loaded_patch(uint32_t patch_img_idx, const PatchSym *syms, size_t sym_count) {
    if (g_patches_count == g_patches_cap) {
        size_t new_cap = g_patches_cap ? g_patches_cap * 2 : 64;
        LoadedPatchRecord *grown = (LoadedPatchRecord *)realloc(g_patches, new_cap * sizeof(LoadedPatchRecord));
        if (!grown) return -1;
        g_patches = grown;
        g_patches_cap = new_cap;
    }
    int patch_id = (int)g_patches_count++;
    g_patches[patch_id].img_idx = patch_img_idx;
    g_patches[patch_id].live_sym_count = 0;

    ensure_owner_table_capacity(sym_count);
    if (!g_owner_buckets) {
        g_patches[patch_id].live_sym_count = (int)sym_count;
        return patch_id;
    }

    size_t mask = g_owner_cap - 1;
    for (size_t i = 0; i < sym_count; i++) {
        uint64_t h = syms[i].hash;
        const char *name = syms[i].name;
        size_t idx = (size_t)h & mask;
        for (;;) {
            SymOwnerEntry *e = &g_owner_buckets[idx];
            if (!e->name) {
                e->name = strdup(name);
                e->hash = h;
                e->owner_patch_id = patch_id;
                g_owner_used++;
                g_patches[patch_id].live_sym_count++;
                break;
            }
            if (e->hash == h && strcmp(e->name, name) == 0) {
                int prev_owner = e->owner_patch_id;
                if (prev_owner != patch_id) {
                    if (prev_owner >= 0 && (size_t)prev_owner < g_patches_count && g_patches[prev_owner].live_sym_count > 0) {
                        g_patches[prev_owner].live_sym_count--;
                    }
                    e->owner_patch_id = patch_id;
                    g_patches[patch_id].live_sym_count++;
                }
                break;
            }
            idx = (idx + 1) & mask;
        }
    }
    return patch_id;
}

static void ensure_base_images_discovered(int exclude_patch_idx) {
    if (g_base_images_discovered) return;
    uint32_t img_count = _dyld_image_count();
    uint32_t *arr = (uint32_t *)malloc(img_count * sizeof(uint32_t));
    if (!arr) return;
    size_t n = 0;
    for (uint32_t i = 0; i < img_count; i++) {
        if ((int)i == exclude_patch_idx) continue;
        const char *name = _dyld_get_image_name(i);
        if (!name) continue;
        if (strstr(name, "patch_") != NULL) continue;
        if (is_app_image_name(name)) {
            arr[n++] = i;
        }
    }
    g_base_images = arr;
    g_base_images_count = n;
    g_base_images_discovered = YES;
}

// ============================================================================
// Wave 2: Zero-Frontend In-Process Literal Fast-Path (PC-Scoped RCU STRPATCH)
// ============================================================================

typedef struct {
    uint64_t w0;
    uint64_t w1;
} MoteSwiftString;

typedef MoteSwiftString (*MoteBuiltinStrFn)(const char *ptr, uintptr_t utf8Len, uint32_t isASCII);

static MoteBuiltinStrFn g_orig_builtin_str = NULL;
static BOOL g_builtin_str_hook_installed = NO;

// Eternal string arena: Swift's String.init(_builtinStringLiteral:...) assumes
// pointers have static (__TEXT,__cstring) lifetime, so interned replacement
// literals are deduplicated and kept alive for the lifetime of the process.
typedef struct {
    char *ptr;
    size_t len;
    uint32_t is_ascii;
} ImmortalStr;

static ImmortalStr *g_immortal_pool = NULL;
static size_t g_immortal_count = 0;
static size_t g_immortal_cap = 0;

static ImmortalStr intern_immortal_string(const char *s, size_t len) {
    for (size_t i = 0; i < g_immortal_count; i++) {
        if (g_immortal_pool[i].len == len && memcmp(g_immortal_pool[i].ptr, s, len) == 0) {
            return g_immortal_pool[i];
        }
    }
    char *copy = (char *)malloc(len + 1);
    if (!copy) {
        ImmortalStr empty = {(char *)"", 0, 1};
        return empty;
    }
    memcpy(copy, s, len);
    copy[len] = '\0';
    uint32_t ascii = 1;
    for (size_t i = 0; i < len; i++) {
        if (((uint8_t)copy[i]) >= 0x80) {
            ascii = 0;
            break;
        }
    }
    ImmortalStr item = {copy, len, ascii};
    if (g_immortal_count == g_immortal_cap) {
        size_t new_cap = g_immortal_cap ? g_immortal_cap * 2 : 128;
        ImmortalStr *grown = (ImmortalStr *)realloc(g_immortal_pool, new_cap * sizeof(ImmortalStr));
        if (grown) {
            g_immortal_pool = grown;
            g_immortal_cap = new_cap;
        }
    }
    if (g_immortal_count < g_immortal_cap) {
        g_immortal_pool[g_immortal_count++] = item;
    }
    return item;
}

typedef struct {
    const char *old_ptr;
    size_t old_len;
    const char *new_ptr;
    size_t new_len;
    uint32_t new_is_ascii;
} StrReplaceRule;

typedef struct {
    uintptr_t start_pc;
    uintptr_t end_pc;
    uint32_t rule_offset;
    uint32_t rule_count;
} StrPatchPCRange;

typedef struct {
    StrPatchPCRange *ranges;
    size_t range_count;
    StrReplaceRule *rules;
    size_t rule_count;
} StrPatchSnapshot;

static _Atomic(const StrPatchSnapshot *) g_strpatch_snapshot = NULL;

static MoteSwiftString mote_hook_builtinStringLiteral(const char *ptr, uintptr_t utf8Len, uint32_t isASCII) {
    const StrPatchSnapshot *snap = atomic_load_explicit(&g_strpatch_snapshot, memory_order_acquire);
    if (snap != NULL && snap->range_count > 0 && ptr != NULL) {
        uintptr_t caller_pc = (uintptr_t)__builtin_return_address(0);
        size_t lo = 0;
        size_t hi = snap->range_count;
        while (lo < hi) {
            size_t mid = lo + ((hi - lo) >> 1);
            const StrPatchPCRange *r = &snap->ranges[mid];
            if (caller_pc < r->start_pc) {
                hi = mid;
            } else if (caller_pc >= r->end_pc) {
                lo = mid + 1;
            } else {
                const StrReplaceRule *rules = snap->rules + r->rule_offset;
                for (uint32_t k = 0; k < r->rule_count; k++) {
                    if (rules[k].old_len == (size_t)utf8Len && memcmp(ptr, rules[k].old_ptr, (size_t)utf8Len) == 0) {
                        return g_orig_builtin_str(rules[k].new_ptr, (uintptr_t)rules[k].new_len, rules[k].new_is_ascii);
                    }
                }
                break;
            }
        }
    }
    return g_orig_builtin_str(ptr, utf8Len, isASCII);
}

// Per-image sorted __TEXT,__text symbol span cache for resolving exact [start_pc, end_pc)
// of public, internal, private, and outlined SwiftUI closure functions.
typedef struct {
    const char *name;
    uint64_t hash;
    uintptr_t start_pc;
    uintptr_t end_pc;
} ImageTextSpan;

typedef struct {
    const struct mach_header_64 *hdr;
    ImageTextSpan *spans;
    size_t count;
    BOOL valid;
} CachedImageTextSpans;

static CachedImageTextSpans *g_text_spans_cache = NULL;
static size_t g_text_spans_cap = 0;

static int cmp_text_span_by_addr(const void *a, const void *b) {
    const ImageTextSpan *sa = (const ImageTextSpan *)a;
    const ImageTextSpan *sb = (const ImageTextSpan *)b;
    if (sa->start_pc < sb->start_pc) return -1;
    if (sa->start_pc > sb->start_pc) return 1;
    return 0;
}

static const CachedImageTextSpans *get_or_build_image_text_spans(uint32_t img_idx) {
    const struct mach_header_64 *hdr = (const struct mach_header_64 *)_dyld_get_image_header(img_idx);
    if (!hdr) return NULL;

    if ((size_t)img_idx >= g_text_spans_cap) {
        size_t new_cap = g_text_spans_cap ? g_text_spans_cap * 2 : 1024;
        while (new_cap <= (size_t)img_idx) new_cap *= 2;
        CachedImageTextSpans *grown = (CachedImageTextSpans *)realloc(g_text_spans_cache, new_cap * sizeof(CachedImageTextSpans));
        if (!grown) return NULL;
        memset(grown + g_text_spans_cap, 0, (new_cap - g_text_spans_cap) * sizeof(CachedImageTextSpans));
        g_text_spans_cache = grown;
        g_text_spans_cap = new_cap;
    }

    CachedImageTextSpans *entry = &g_text_spans_cache[img_idx];
    if (entry->valid && entry->hdr == hdr) {
        return entry;
    }
    if (entry->spans) {
        free(entry->spans);
        entry->spans = NULL;
        entry->count = 0;
    }

    intptr_t slide = _dyld_get_image_vmaddr_slide(img_idx);
    const struct symtab_command *symtab_cmd = NULL;
    const struct segment_command_64 *linkedit_seg = NULL;
    uint8_t text_sect_idx = 0;
    uint8_t cur_sect_idx = 0;
    uintptr_t text_end_pc = 0;

    uintptr_t cur = (uintptr_t)(hdr + 1);
    for (uint32_t i = 0; i < hdr->ncmds; i++) {
        const struct load_command *lc = (const struct load_command *)cur;
        if (lc->cmd == LC_SYMTAB) {
            symtab_cmd = (const struct symtab_command *)lc;
        } else if (lc->cmd == LC_SEGMENT_64) {
            const struct segment_command_64 *seg = (const struct segment_command_64 *)lc;
            if (strcmp(seg->segname, SEG_LINKEDIT) == 0) {
                linkedit_seg = seg;
            }
            const struct section_64 *sects = (const struct section_64 *)(seg + 1);
            for (uint32_t s = 0; s < seg->nsects; s++) {
                cur_sect_idx++;
                if (strcmp(seg->segname, "__TEXT") == 0 && strcmp(sects[s].sectname, "__text") == 0) {
                    text_sect_idx = cur_sect_idx;
                    text_end_pc = (uintptr_t)slide + (uintptr_t)sects[s].addr + (uintptr_t)sects[s].size;
                }
            }
        }
        cur += lc->cmdsize;
    }

    entry->hdr = hdr;
    entry->valid = YES;
    if (!symtab_cmd || !linkedit_seg || text_sect_idx == 0) {
        return entry;
    }

    uintptr_t linkedit_base = (uintptr_t)slide + linkedit_seg->vmaddr - linkedit_seg->fileoff;
    const struct nlist_64 *syms = (const struct nlist_64 *)(linkedit_base + symtab_cmd->symoff);
    const char *strtab = (const char *)(linkedit_base + symtab_cmd->stroff);

    size_t cap = 256;
    size_t n = 0;
    ImageTextSpan *arr = (ImageTextSpan *)malloc(cap * sizeof(ImageTextSpan));
    if (!arr) return entry;

    for (uint32_t i = 0; i < symtab_cmd->nsyms; i++) {
        const struct nlist_64 *nl = &syms[i];
        if ((nl->n_type & N_TYPE) != N_SECT) continue;
        if (nl->n_type & N_STAB) continue;
        if (nl->n_sect != text_sect_idx) continue;
        const char *name = strtab + nl->n_un.n_strx;
        if (!name || name[0] == '\0' || strncmp(name, "ltmp", 4) == 0) continue;

        if (n == cap) {
            cap *= 2;
            ImageTextSpan *tmp = (ImageTextSpan *)realloc(arr, cap * sizeof(ImageTextSpan));
            if (!tmp) break;
            arr = tmp;
        }
        arr[n].name = name;
        arr[n].hash = fnv1a_64(name);
        arr[n].start_pc = (uintptr_t)(nl->n_value + (uint64_t)slide);
        arr[n].end_pc = text_end_pc;
        n++;
    }

    if (n > 0) {
        qsort(arr, n, sizeof(ImageTextSpan), cmp_text_span_by_addr);
        // Compute tight end_pc for each symbol as the next distinct start_pc in __text.
        uintptr_t next_distinct = text_end_pc;
        for (ssize_t i = (ssize_t)n - 1; i >= 0; i--) {
            if ((size_t)i + 1 < n && arr[i + 1].start_pc > arr[i].start_pc) {
                next_distinct = arr[i + 1].start_pc;
            }
            arr[i].end_pc = next_distinct;
        }
    }

    entry->spans = arr;
    entry->count = n;
    return entry;
}

static BOOL find_active_symbol_pc_range(const char *sym_name, uint64_t sym_hash, uintptr_t *out_start, uintptr_t *out_end) {
    // Search newest loaded patches first so literal edits on top of an already
    // hot-patched file match the live patch_k.dylib function bodies.
    for (ssize_t p = (ssize_t)g_patches_count - 1; p >= 0; p--) {
        if (g_patches[p].live_sym_count <= 0) continue;
        const CachedImageTextSpans *ts = get_or_build_image_text_spans(g_patches[p].img_idx);
        if (!ts) continue;
        for (size_t i = 0; i < ts->count; i++) {
            if (ts->spans[i].hash == sym_hash && strcmp(ts->spans[i].name, sym_name) == 0) {
                *out_start = ts->spans[i].start_pc;
                *out_end = ts->spans[i].end_pc;
                return YES;
            }
        }
    }
    for (size_t b = 0; b < g_base_images_count; b++) {
        const CachedImageTextSpans *ts = get_or_build_image_text_spans(g_base_images[b]);
        if (!ts) continue;
        for (size_t i = 0; i < ts->count; i++) {
            if (ts->spans[i].hash == sym_hash && strcmp(ts->spans[i].name, sym_name) == 0) {
                *out_start = ts->spans[i].start_pc;
                *out_end = ts->spans[i].end_pc;
                return YES;
            }
        }
    }
    return NO;
}

static NSMutableDictionary<NSString *, NSDictionary *> *g_file_strpatches = nil;

static int cmp_pc_range(const void *a, const void *b) {
    const StrPatchPCRange *ra = (const StrPatchPCRange *)a;
    const StrPatchPCRange *rb = (const StrPatchPCRange *)b;
    if (ra->start_pc < rb->start_pc) return -1;
    if (ra->start_pc > rb->start_pc) return 1;
    return 0;
}

static void install_builtin_str_hook_on_image(uint32_t img_idx) {
    if (!g_orig_builtin_str) return;
    static const char *kSym = "_$sSS21_builtinStringLiteral17utf8CodeUnitCount7isASCIISSBp_BwBi1_tcfC";
    PatchSym single = {kSym, (void *)&mote_hook_builtinStringLiteral, fnv1a_64(kSym)};
    PatchSymTable tbl = {NULL, 0};
    if (init_patch_sym_table(&tbl, &single, 1)) {
        (void)rebind_image_got_cached(img_idx, &tbl, NULL);
        free(tbl.buckets);
    }
}

static void ensure_builtin_str_hook_installed(void) {
    if (!g_orig_builtin_str) {
        g_orig_builtin_str = (MoteBuiltinStrFn)dlsym(RTLD_DEFAULT, "$sSS21_builtinStringLiteral17utf8CodeUnitCount7isASCIISSBp_BwBi1_tcfC");
    }
    if (!g_orig_builtin_str) return;
    ensure_base_images_discovered(-1);
    if (!g_builtin_str_hook_installed) {
        for (size_t i = 0; i < g_base_images_count; i++) {
            install_builtin_str_hook_on_image(g_base_images[i]);
        }
        for (size_t p = 0; p < g_patches_count; p++) {
            if (g_patches[p].live_sym_count > 0) {
                install_builtin_str_hook_on_image(g_patches[p].img_idx);
            }
        }
        g_builtin_str_hook_installed = YES;
    }
}

// Rebuilds and publishes an immutable RCU StrPatchSnapshot across all active files.
// Must be called while holding g_reload_lock. Note: retired snapshots are tiny
// (<2 KiB) and intentionally retained briefly/immortally so lock-free readers
// in flight on the main UI thread never observe freed memory.
static size_t rebuild_strpatch_snapshot_locked(void) {
    if (!g_file_strpatches || g_file_strpatches.count == 0) {
        atomic_store_explicit(&g_strpatch_snapshot, NULL, memory_order_release);
        return 0;
    }

    size_t rules_cap = 32;
    size_t rules_n = 0;
    StrReplaceRule *rules = (StrReplaceRule *)malloc(rules_cap * sizeof(StrReplaceRule));

    size_t ranges_cap = 128;
    size_t ranges_n = 0;
    StrPatchPCRange *ranges = (StrPatchPCRange *)malloc(ranges_cap * sizeof(StrPatchPCRange));

    if (!rules || !ranges) {
        free(rules);
        free(ranges);
        return 0;
    }

    for (NSString *key in g_file_strpatches) {
        NSDictionary *entry = g_file_strpatches[key];
        NSArray<NSDictionary *> *repls = entry[@"replacements"];
        NSArray<NSString *> *symbols = entry[@"symbols"];
        if (repls.count == 0 || symbols.count == 0) continue;

        uint32_t rule_off = (uint32_t)rules_n;
        uint32_t rule_cnt = 0;
        for (NSDictionary *rep in repls) {
            NSString *oldStr = rep[@"old"];
            NSString *newStr = rep[@"new"];
            if (!oldStr || !newStr) continue;
            NSData *oldData = [oldStr dataUsingEncoding:NSUTF8StringEncoding];
            NSData *newData = [newStr dataUsingEncoding:NSUTF8StringEncoding];
            if (!oldData || !newData || oldData.length == 0) continue;

            ImmortalStr oldImm = intern_immortal_string((const char *)oldData.bytes, oldData.length);
            ImmortalStr newImm = intern_immortal_string((const char *)newData.bytes, newData.length);

            if (rules_n == rules_cap) {
                rules_cap *= 2;
                StrReplaceRule *tmp = (StrReplaceRule *)realloc(rules, rules_cap * sizeof(StrReplaceRule));
                if (!tmp) break;
                rules = tmp;
            }
            rules[rules_n].old_ptr = oldImm.ptr;
            rules[rules_n].old_len = oldImm.len;
            rules[rules_n].new_ptr = newImm.ptr;
            rules[rules_n].new_len = newImm.len;
            rules[rules_n].new_is_ascii = newImm.is_ascii;
            rules_n++;
            rule_cnt++;
        }
        if (rule_cnt == 0) continue;

        for (NSString *sym in symbols) {
            const char *cSym = sym.UTF8String;
            if (!cSym || cSym[0] == '\0') continue;
            uintptr_t spc = 0, epc = 0;
            if (find_active_symbol_pc_range(cSym, fnv1a_64(cSym), &spc, &epc) && epc > spc) {
                if (ranges_n == ranges_cap) {
                    ranges_cap *= 2;
                    StrPatchPCRange *tmp = (StrPatchPCRange *)realloc(ranges, ranges_cap * sizeof(StrPatchPCRange));
                    if (!tmp) break;
                    ranges = tmp;
                }
                ranges[ranges_n].start_pc = spc;
                ranges[ranges_n].end_pc = epc;
                ranges[ranges_n].rule_offset = rule_off;
                ranges[ranges_n].rule_count = rule_cnt;
                ranges_n++;
            }
        }
    }

    if (ranges_n == 0 || rules_n == 0) {
        free(rules);
        free(ranges);
        atomic_store_explicit(&g_strpatch_snapshot, NULL, memory_order_release);
        return 0;
    }

    qsort(ranges, ranges_n, sizeof(StrPatchPCRange), cmp_pc_range);
    // Coalesce or trim any overlapping spans from duplicate symbol aliases at identical addresses.
    size_t dedup = 0;
    for (size_t i = 0; i < ranges_n; i++) {
        if (dedup > 0 && ranges[i].start_pc < ranges[dedup - 1].end_pc) {
            if (ranges[i].start_pc == ranges[dedup - 1].start_pc) {
                continue;
            }
            ranges[dedup - 1].end_pc = ranges[i].start_pc;
        }
        ranges[dedup++] = ranges[i];
    }

    StrPatchSnapshot *snap = (StrPatchSnapshot *)malloc(sizeof(StrPatchSnapshot));
    if (!snap) {
        free(rules);
        free(ranges);
        return 0;
    }
    snap->ranges = ranges;
    snap->range_count = dedup;
    snap->rules = rules;
    snap->rule_count = rules_n;

    atomic_store_explicit(&g_strpatch_snapshot, snap, memory_order_release);
    return dedup;
}

static NSArray<UIWindow *> *all_windows(void) {
    NSMutableArray<UIWindow *> *wins = [NSMutableArray array];
    for (UIScene *scene in UIApplication.sharedApplication.connectedScenes) {
        if ([scene isKindOfClass:[UIWindowScene class]]) {
            UIWindowScene *ws = (UIWindowScene *)scene;
            [wins addObjectsFromArray:ws.windows];
        }
    }
    return wins;
}

static double force_swiftui_redraw(NSString *mode) {
    __block double redrawMs = 0.0;
    static AGGraphVoidFn invalidateAll = NULL;
    static AGGraphVoidFn setNeedsUpdate = NULL;
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        invalidateAll = (AGGraphVoidFn)dlsym(RTLD_DEFAULT, "AGGraphInvalidateAllValues");
        setNeedsUpdate = (AGGraphVoidFn)dlsym(RTLD_DEFAULT, "AGGraphSetNeedsUpdate");
    });

    dispatch_sync(dispatch_get_main_queue(), ^{
        double t0 = now_ms();
        if (([mode isEqualToString:@"ag"] || [mode isEqualToString:@"auto"]) && invalidateAll && setNeedsUpdate) {
            void *snapshot_graphs[128];
            int count = 0;
            os_unfair_lock_lock(&g_graphs_lock);
            count = g_graphs_count;
            if (count > 0) {
                memcpy(snapshot_graphs, g_graphs, (size_t)count * sizeof(void *));
            }
            os_unfair_lock_unlock(&g_graphs_lock);
            for (int i = 0; i < count; i++) {
                invalidateAll(snapshot_graphs[i]);
                setNeedsUpdate(snapshot_graphs[i]);
            }
        }

        NSArray<UIWindow *> *wins = all_windows();
        for (UIWindow *w in wins) {
            if ([mode isEqualToString:@"trait"]) {
                UIUserInterfaceStyle orig = w.overrideUserInterfaceStyle;
                UIUserInterfaceStyle flipped = (orig == UIUserInterfaceStyleDark) ? UIUserInterfaceStyleLight : UIUserInterfaceStyleDark;
                w.overrideUserInterfaceStyle = flipped;
                [w layoutIfNeeded];
                w.overrideUserInterfaceStyle = orig;
                [w layoutIfNeeded];
            }
            if (w.rootViewController.view) {
                [w.rootViewController.view setNeedsLayout];
                [w.rootViewController.view layoutIfNeeded];
            }
            [w setNeedsLayout];
            [w layoutIfNeeded];
        }
        // Pump a short runloop turn so UIHostingController's transaction observer
        // commits the invalidated AttributeGraph and UINavigationBar updates
        // synchronously before returning.
        CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.002, false);
        [CATransaction flush];
        redrawMs = now_ms() - t0;
    });
    return redrawMs;
}

static NSString *json_string(id obj) {
    NSData *d = [NSJSONSerialization dataWithJSONObject:obj options:0 error:nil];
    return d ? [[NSString alloc] initWithData:d encoding:NSUTF8StringEncoding] : @"{\"ok\":false,\"error\":\"json encode failed\"}";
}

static NSString *expected_token(void) {
    const char *tok = getenv("MOTE_HOT_RELOAD_TOKEN");
    if (!tok || tok[0] == '\0') return nil;
    return [NSString stringWithUTF8String:tok];
}

static os_unfair_lock g_reload_lock = OS_UNFAIR_LOCK_INIT;

static NSString *handle_command(NSString *line) {
    NSString *trimmed = [line stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceAndNewlineCharacterSet]];
    if ([trimmed isEqualToString:@"PING"]) {
        return json_string(@{
            @"ok": @YES,
            @"pid": @(getpid()),
        });
    }

    if ([trimmed hasPrefix:@"STRPATCH "]) {
        NSString *jsonPart = [trimmed substringFromIndex:9];
        NSData *jsonData = [jsonPart dataUsingEncoding:NSUTF8StringEncoding];
        NSDictionary *payload = jsonData ? [NSJSONSerialization JSONObjectWithData:jsonData options:0 error:nil] : nil;
        if (![payload isKindOfClass:[NSDictionary class]]) {
            return json_string(@{@"ok": @NO, @"error": @"invalid STRPATCH json"});
        }
        NSString *reqToken = [payload[@"token"] isKindOfClass:[NSString class]] ? payload[@"token"] : @"";
        NSString *expected = expected_token();
        if (expected.length > 0 && ![reqToken isEqualToString:expected]) {
            return json_string(@{@"ok": @NO, @"error": @"unauthorized"});
        }
        NSString *fileKey = [payload[@"fileKey"] isKindOfClass:[NSString class]] ? payload[@"fileKey"] : @"";
        NSArray *symbols = [payload[@"symbols"] isKindOfClass:[NSArray class]] ? payload[@"symbols"] : @[];
        NSArray *replacements = [payload[@"replacements"] isKindOfClass:[NSArray class]] ? payload[@"replacements"] : @[];
        if (fileKey.length == 0) {
            return json_string(@{@"ok": @NO, @"error": @"missing fileKey"});
        }

        double t_start = now_ms();
        os_unfair_lock_lock(&g_reload_lock);
        ensure_builtin_str_hook_installed();
        if (!g_orig_builtin_str) {
            os_unfair_lock_unlock(&g_reload_lock);
            return json_string(@{@"ok": @NO, @"error": @"Swift _builtinStringLiteral symbol unavailable"});
        }
        if (!g_file_strpatches) {
            g_file_strpatches = [NSMutableDictionary dictionary];
        }
        if (replacements.count == 0) {
            [g_file_strpatches removeObjectForKey:fileKey];
        } else {
            g_file_strpatches[fileKey] = @{
                @"symbols": symbols,
                @"replacements": replacements,
            };
        }
        size_t matched_ranges = rebuild_strpatch_snapshot_locked();
        double t_rebind = now_ms();
        os_unfair_lock_unlock(&g_reload_lock);

        if (replacements.count > 0 && matched_ranges == 0) {
            return json_string(@{@"ok": @NO, @"error": @"no matching active code ranges for literal patch"});
        }

        double redrawMs = force_swiftui_redraw(@"auto");
        double t_end = now_ms();

        return json_string(@{
            @"ok": @YES,
            @"reboundCount": @(replacements.count),
            @"dlopenMs": @(0.0),
            @"rebindMs": @(t_rebind - t_start),
            @"redrawMs": @(redrawMs),
            @"totalMs": @(t_end - t_start),
            @"pid": @(getpid())
        });
    }

    if ([trimmed hasPrefix:@"LOAD "]) {
        NSArray<NSString *> *parts = [trimmed componentsSeparatedByString:@" "];
        if (parts.count < 2) {
            return json_string(@{@"ok": @NO, @"error": @"missing path"});
        }
        NSString *path = parts[1];
        NSString *mode = parts.count > 2 ? parts[2] : @"auto";
        NSString *reqToken = parts.count > 3 ? parts[3] : @"";

        NSString *expected = expected_token();
        if (expected.length > 0 && ![reqToken isEqualToString:expected]) {
            return json_string(@{@"ok": @NO, @"error": @"unauthorized"});
        }

        os_unfair_lock_lock(&g_reload_lock);

        double t_start = now_ms();
        void *handle = dlopen(path.UTF8String, RTLD_NOW | RTLD_GLOBAL);
        double t_dlopen = now_ms();
        if (!handle) {
            const char *err = dlerror();
            os_unfair_lock_unlock(&g_reload_lock);
            return json_string(@{
                @"ok": @NO,
                @"rolledBack": @YES,
                @"error": err ? [NSString stringWithUTF8String:err] : @"dlopen returned NULL"
            });
        }

        int patch_idx = find_image_index_by_path(path.UTF8String);
        if (patch_idx < 0) {
            dlclose(handle);
            os_unfair_lock_unlock(&g_reload_lock);
            return json_string(@{@"ok": @NO, @"rolledBack": @YES, @"error": @"loaded dylib not found in dyld image list"});
        }

        ensure_base_images_discovered(patch_idx);

        NSString *missingHidden = nil;
        (void)resolve_hidden_stubs(handle, &missingHidden);
        if (missingHidden != nil) {
            dlclose(handle);
            os_unfair_lock_unlock(&g_reload_lock);
            return json_string(@{
                @"ok": @NO,
                @"rolledBack": @YES,
                @"error": [NSString stringWithFormat:@"unresolved hidden symbol: %@", missingHidden]
            });
        }

        PatchSym *patch_syms = NULL;
        size_t patch_count = 0;
        collect_patch_symbols((uint32_t)patch_idx, &patch_syms, &patch_count);

        PatchSymTable patch_tbl = {NULL, 0};
        if (patch_count > 0) {
            init_patch_sym_table(&patch_tbl, patch_syms, patch_count);
        }

        GOTUndoLog undo = {NULL, 0, 0, NO};
        int total_rebound = 0;

        if (patch_tbl.buckets != NULL) {
            for (size_t i = 0; i < g_base_images_count && !undo.failed; i++) {
                total_rebound += rebind_image_got_cached(g_base_images[i], &patch_tbl, &undo);
            }
            for (size_t p = 0; p < g_patches_count && !undo.failed; p++) {
                if (g_patches[p].live_sym_count <= 0) continue;
                total_rebound += rebind_image_got_cached(g_patches[p].img_idx, &patch_tbl, &undo);
            }
        }

        if (undo.failed) {
            rollback_got_undo(&undo);
            free(undo.items);
            free(patch_tbl.buckets);
            free(patch_syms);
            dlclose(handle);
            os_unfair_lock_unlock(&g_reload_lock);
            return json_string(@{
                @"ok": @NO,
                @"rolledBack": @YES,
                @"error": @"GOT vm_protect failed; rolled back to previous patch"
            });
        }
        free(undo.items);

        (void)register_loaded_patch((uint32_t)patch_idx, patch_syms, patch_count);

        // If the string-literal hook is active, ensure the new patch dylib's GOT
        // also routes _builtinStringLiteral through our hook and clear any stale
        // STRPATCH entry whose symbols were just freshly recompiled into this dylib.
        if (g_builtin_str_hook_installed) {
            install_builtin_str_hook_on_image((uint32_t)patch_idx);
            if (g_file_strpatches.count > 0 && patch_tbl.buckets != NULL) {
                NSMutableArray<NSString *> *keysToClear = [NSMutableArray array];
                for (NSString *fKey in g_file_strpatches) {
                    NSArray<NSString *> *syms = g_file_strpatches[fKey][@"symbols"];
                    for (NSString *s in syms) {
                        const char *cs = s.UTF8String;
                        if (cs && lookup_patch_sym_fast(&patch_tbl, cs, fnv1a_64(cs)) != NULL) {
                            [keysToClear addObject:fKey];
                            break;
                        }
                    }
                }
                if (keysToClear.count > 0) {
                    [g_file_strpatches removeObjectsForKeys:keysToClear];
                    (void)rebuild_strpatch_snapshot_locked();
                }
            }
        }

        double t_rebind = now_ms();
        free(patch_tbl.buckets);
        free(patch_syms);
        os_unfair_lock_unlock(&g_reload_lock);

        double redrawMs = force_swiftui_redraw(mode);
        double t_end = now_ms();

        return json_string(@{
            @"ok": @YES,
            @"reboundCount": @(total_rebound),
            @"dlopenMs": @(t_dlopen - t_start),
            @"rebindMs": @(t_rebind - t_dlopen),
            @"redrawMs": @(redrawMs),
            @"totalMs": @(t_end - t_start),
            @"pid": @(getpid())
        });
    }

    return json_string(@{@"ok": @NO, @"error": @"unknown command"});
}

static void serve_client_connection(int cfd) {
    int yes = 1;
    setsockopt(cfd, IPPROTO_TCP, TCP_NODELAY, &yes, sizeof(yes));

    size_t cap = 65536;
    char *buf = (char *)malloc(cap);
    if (!buf) {
        close(cfd);
        return;
    }
    size_t buffered = 0;

    for (;;) {
        if (buffered + 4096 >= cap) {
            if (cap >= 4 * 1024 * 1024) {
                buffered = 0;
            } else {
                size_t new_cap = cap * 2;
                char *grown = (char *)realloc(buf, new_cap);
                if (!grown) {
                    buffered = 0;
                } else {
                    buf = grown;
                    cap = new_cap;
                }
            }
        }
        ssize_t n = read(cfd, buf + buffered, cap - 1 - buffered);
        if (n <= 0) {
            if (n < 0 && errno == EINTR) continue;
            break;
        }
        buffered += (size_t)n;
        buf[buffered] = '\0';

        char *start = buf;
        char *nl = NULL;
        while ((nl = strchr(start, '\n')) != NULL) {
            *nl = '\0';
            @autoreleasepool {
                NSString *req = [NSString stringWithUTF8String:start];
                if (req.length > 0) {
                    NSString *resp = handle_command(req);
                    NSString *out = [resp stringByAppendingString:@"\n"];
                    const char *bytes = out.UTF8String;
                    size_t total = strlen(bytes);
                    size_t sent = 0;
                    while (sent < total) {
                        ssize_t w = write(cfd, bytes + sent, total - sent);
                        if (w <= 0) {
                            if (w < 0 && errno == EINTR) continue;
                            free(buf);
                            close(cfd);
                            return;
                        }
                        sent += (size_t)w;
                    }
                }
            }
            start = nl + 1;
        }

        size_t remaining = (size_t)((buf + buffered) - start);
        if (remaining > 0 && start != buf) {
            memmove(buf, start, remaining);
        }
        buffered = remaining;
    }
    free(buf);
    close(cfd);
}

static void start_server(int port) {
    int fd = socket(AF_INET, SOCK_STREAM, 0);
    if (fd < 0) {
        NSLog(@"[MoteHotReload] socket() failed: %d", errno);
        return;
    }
    int yes = 1;
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &yes, sizeof(yes));

    struct sockaddr_in addr;
    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = inet_addr("127.0.0.1");
    addr.sin_port = htons((uint16_t)port);

    if (bind(fd, (struct sockaddr *)&addr, sizeof(addr)) < 0) {
        NSLog(@"[MoteHotReload] bind(127.0.0.1:%d) failed: %d", port, errno);
        close(fd);
        return;
    }
    if (listen(fd, 8) < 0) {
        NSLog(@"[MoteHotReload] listen() failed: %d", errno);
        close(fd);
        return;
    }
    NSLog(@"[MoteHotReload] listening on 127.0.0.1:%d pid=%d", port, getpid());

    for (;;) {
        int cfd = accept(fd, NULL, NULL);
        if (cfd < 0) {
            if (errno == EINTR) continue;
            break;
        }
        dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INTERACTIVE, 0), ^{
            serve_client_connection(cfd);
        });
    }
    close(fd);
}

__attribute__((constructor))
static void mote_hot_reload_init(void) {
    const char *port_env = getenv("MOTE_HOT_RELOAD_PORT");
    if (!port_env || port_env[0] == '\0') {
        return;
    }
    int port = atoi(port_env);
    if (port <= 0 || port > 65535) {
        return;
    }
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INTERACTIVE, 0), ^{
        start_server(port);
    });
}
