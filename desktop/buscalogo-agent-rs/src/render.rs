//! Como a janela é desenhada em cada sistema, e o aviso quando ela não abre.

/// OpenGL: gasta menos memória, e o Mesa sempre tem uma versão por software.
#[cfg(not(windows))]
pub fn options(viewport: egui::ViewportBuilder, centered: bool) -> eframe::NativeOptions {
    eframe::NativeOptions { viewport, centered, renderer: eframe::Renderer::Glow, ..Default::default() }
}

/// DirectX 12. Sem driver de vídeo (máquina virtual, acesso remoto), o Windows
/// só tem OpenGL 1.1, que não basta, mas executa o DirectX por software.
#[cfg(windows)]
pub fn options(viewport: egui::ViewportBuilder, centered: bool) -> eframe::NativeOptions {
    use std::sync::Arc;

    use eframe::egui_wgpu::{WgpuConfiguration, WgpuSetup, WgpuSetupCreateNew};

    let mut setup = WgpuSetupCreateNew::without_display_handle();
    setup.instance_descriptor.backends = wgpu::Backends::DX12;
    setup.power_preference = wgpu::PowerPreference::LowPower;
    let describe = setup.device_descriptor;
    setup.device_descriptor = Arc::new(move |adapter| wgpu::DeviceDescriptor {
        memory_hints: wgpu::MemoryHints::MemoryUsage,
        ..describe(adapter)
    });
    let (viewport, centered) = match work_area().filter(|_| centered) {
        Some(area) => (fit(viewport, area), false),
        None => (viewport, centered),
    };
    eframe::NativeOptions {
        viewport,
        centered,
        renderer: eframe::Renderer::Wgpu,
        wgpu_options: WgpuConfiguration { wgpu_setup: WgpuSetup::CreateNew(setup), ..Default::default() },
        ..Default::default()
    }
}

/// No meio do espaço livre. O `centered` conta a barra de tarefas como livre, e
/// em telas baixas o fim da janela ficaria atrás dela.
#[cfg(windows)]
fn fit(viewport: egui::ViewportBuilder, area: egui::Rect) -> egui::ViewportBuilder {
    let size = viewport.inner_size.unwrap_or(area.size()).min(area.size());
    viewport.with_inner_size(size).with_position(area.center() - size / 2.0)
}

/// A tela principal sem a barra de tarefas, em pontos.
#[cfg(windows)]
fn work_area() -> Option<egui::Rect> {
    use windows_sys::Win32::Foundation::RECT;
    use windows_sys::Win32::UI::HiDpi::GetDpiForSystem;
    use windows_sys::Win32::UI::WindowsAndMessaging::{SPI_GETWORKAREA, SystemParametersInfoW};
    let mut r = RECT::default();
    // SAFETY: o sistema preenche um RECT, que é o que esta consulta pede.
    let (ok, dpi) =
        unsafe { (SystemParametersInfoW(SPI_GETWORKAREA, 0, (&raw mut r).cast(), 0), GetDpiForSystem()) };
    let area = egui::Rect::from_min_max(
        egui::pos2(r.left as f32, r.top as f32),
        egui::pos2(r.right as f32, r.bottom as f32),
    );
    (ok != 0 && dpi != 0).then(|| area * (96.0 / dpi as f32))
}

/// Pede os cantos arredondados do Windows 11. O Windows 10 os deixa retos.
#[cfg(windows)]
pub fn round_corners(window: &impl raw_window_handle::HasWindowHandle) {
    use raw_window_handle::RawWindowHandle;
    use windows_sys::Win32::Graphics::Dwm::{
        DWMWA_WINDOW_CORNER_PREFERENCE, DWMWCP_ROUND, DwmSetWindowAttribute,
    };
    let Ok(RawWindowHandle::Win32(handle)) = window.window_handle().map(|h| h.as_raw()) else { return };
    let round = DWMWCP_ROUND;
    // SAFETY: a janela existe, e o valor tem o tipo e o tamanho do atributo.
    unsafe {
        DwmSetWindowAttribute(
            handle.hwnd.get() as _,
            DWMWA_WINDOW_CORNER_PREFERENCE as u32,
            (&raw const round).cast(),
            size_of_val(&round) as u32,
        );
    }
}

/// Mostra por que o app não abriu. No Windows não há terminal para ler.
pub fn alert(text: &str) {
    eprintln!("{text}");
    #[cfg(windows)]
    {
        use windows_sys::Win32::UI::WindowsAndMessaging::{MB_ICONERROR, MB_OK, MessageBoxW};
        let wide = |s: &str| s.encode_utf16().chain([0]).collect::<Vec<u16>>();
        let (text, title) = (wide(text), wide(crate::identity::APP_NAME));
        // SAFETY: textos UTF-16 terminados em zero, vivos durante a chamada.
        unsafe { MessageBoxW(std::ptr::null_mut(), text.as_ptr(), title.as_ptr(), MB_OK | MB_ICONERROR) };
    }
}
