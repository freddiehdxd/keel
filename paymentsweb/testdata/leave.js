// Drives the browser test of the way out to a payment provider. The page
// says which step it is in; this script presses the buttons a customer
// would.
(function () {
  var marker = document.getElementById("test-step");
  if (!marker) {
    return;
  }
  if (marker.dataset.step === "control") {
    // The control: a form whose answer is a plain redirect to another site.
    // If the browser refuses to follow it, the test moves on by itself.
    document.getElementById("direct").submit();
    setTimeout(function () {
      location.href = "/test/buy";
    }, 1500);
    return;
  }
  if (marker.dataset.step === "buy") {
    document.querySelector('form[action="/billing/checkout"] button').click();
  }
})();
