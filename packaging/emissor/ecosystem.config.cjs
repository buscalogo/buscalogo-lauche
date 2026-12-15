// PM2: pm2 start ecosystem.config.cjs && pm2 save
module.exports = {
  apps: [{
    name: "emissor-dominios",
    script: "./emissor",
    // Atrás de um proxy do Agent, acrescente "-proxy IP-do-Agent" para ver o endereço real de quem pede.
    // Acrescente -fechado para suspender registros novos; as consultas continuam.
    args: "servir -dir dados -ouvir [::]:4410",
    cwd: __dirname,
    interpreter: "none",
    exec_mode: "fork",
    instances: 1, // nunca mais de um: as emissões ficam em um único arquivo
    max_memory_restart: "200M",
    restart_delay: 3000,
  }],
};
