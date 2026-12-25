//! Ajustes do alocador da glibc: devolver ao sistema a memória
//! das respostas e da janela fechada, em vez de guardá-la para reutilizar.

#[cfg(all(target_os = "linux", target_env = "gnu"))]
mod glibc {
    use std::ffi::c_int;

    unsafe extern "C" {
        pub fn mallopt(param: c_int, value: c_int) -> c_int;
        pub fn malloc_trim(pad: usize) -> c_int;
    }
    pub const M_MMAP_THRESHOLD: c_int = -3;
    pub const M_ARENA_MAX: c_int = -8;
}

/// Chamar antes de criar threads.
pub fn setup() {
    #[cfg(all(target_os = "linux", target_env = "gnu"))]
    // SAFETY: funções da glibc que só recebem números.
    unsafe {
        glibc::mallopt(glibc::M_ARENA_MAX, 2);
        // Fixo: por padrão ele cresce, e blocos grandes ficam retidos.
        glibc::mallopt(glibc::M_MMAP_THRESHOLD, 128 * 1024);
    }
}

/// Devolve ao sistema as páginas livres. Leva poucos milissegundos.
pub fn release() {
    #[cfg(all(target_os = "linux", target_env = "gnu"))]
    // SAFETY: idem.
    unsafe {
        glibc::malloc_trim(0);
    }
}
