<?php
/**
 * Plugin Name:       Acme Forms
 * Plugin URI:        https://example.com/plugins/acme-forms/
 * Description:       Contact and quote request forms, with spam protection.
 * Version:           1.4.0
 * Requires at least: 6.2
 * Requires PHP:      7.4
 * Author:            Acme Plugins
 * Author URI:        https://example.com/
 * License:           GPL-2.0-or-later
 * Text Domain:       acme-forms
 *
 * @package Acme_Forms
 */

defined( 'ABSPATH' ) || exit;

define( 'ACME_FORMS_VERSION', '1.4.0' );
define( 'ACME_FORMS_BASENAME', plugin_basename( __FILE__ ) );

// Load the plugin's modules.
foreach ( glob( __DIR__ . '/includes/*.php' ) ?: array() as $acme_forms_module ) {
	require_once $acme_forms_module;
}
unset( $acme_forms_module );

register_activation_hook( __FILE__, 'acme_forms_activate' );
register_deactivation_hook( __FILE__, 'acme_forms_deactivate' );

/**
 * Schedules the daily update check.
 */
function acme_forms_activate() {
	if ( ! wp_next_scheduled( 'acme_forms_check_update' ) ) {
		wp_schedule_event( time(), 'daily', 'acme_forms_check_update' );
	}
}

/**
 * Removes the update check.
 */
function acme_forms_deactivate() {
	wp_clear_scheduled_hook( 'acme_forms_check_update' );
}
