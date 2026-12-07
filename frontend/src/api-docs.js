import bundleUrl from "swagger-ui-dist/swagger-ui-bundle.js?url";
import "swagger-ui-dist/swagger-ui.css";

const script = document.createElement("script");
script.src = bundleUrl;
script.onload = () => {
  window.SwaggerUIBundle({
    dom_id: "#swagger-ui",
    url: "/api/v1/swagger.json",
    validatorUrl: null,
  });
};
document.head.append(script);
